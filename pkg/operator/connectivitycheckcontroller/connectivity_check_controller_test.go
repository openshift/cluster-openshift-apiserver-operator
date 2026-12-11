package connectivitycheckcontroller

import (
	"reflect"
	"sort"
	"testing"

	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	discoveryv1listers "k8s.io/client-go/listers/discovery/v1"
	"k8s.io/client-go/tools/cache"
)

func boolPtr(b bool) *bool    { return &b }
func int32Ptr(i int32) *int32 { return &i }
func stringPtr(s string) *string {
	return &s
}

// apiserverEndpointSlice builds an EndpointSlice for the openshift-kube-apiserver/apiserver
// service, labeled for discovery.
func apiserverEndpointSlice(name string, ports []discoveryv1.EndpointPort, endpoints []discoveryv1.Endpoint) *discoveryv1.EndpointSlice {
	return &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "openshift-kube-apiserver",
			Labels:    map[string]string{discoveryv1.LabelServiceName: "apiserver"},
		},
		Ports:     ports,
		Endpoints: endpoints,
	}
}

func TestListAddressesForKubeAPIServerServiceEndpoints(t *testing.T) {
	port6443 := []discoveryv1.EndpointPort{{Port: int32Ptr(6443)}}

	tests := []struct {
		name     string
		slices   []*discoveryv1.EndpointSlice
		expected []endpointInfo
	}{
		{
			name: "ready endpoint is included",
			slices: []*discoveryv1.EndpointSlice{
				apiserverEndpointSlice("apiserver-abc", port6443, []discoveryv1.Endpoint{
					{Addresses: []string{"10.0.0.1"}, NodeName: stringPtr("node-a"), Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)}},
				}),
			},
			expected: []endpointInfo{{hostName: "10.0.0.1", port: "6443", nodeName: "node-a"}},
		},
		{
			name: "nil Ready is treated as ready",
			slices: []*discoveryv1.EndpointSlice{
				apiserverEndpointSlice("apiserver-abc", port6443, []discoveryv1.Endpoint{
					{Addresses: []string{"10.0.0.1"}, NodeName: stringPtr("node-a")},
				}),
			},
			expected: []endpointInfo{{hostName: "10.0.0.1", port: "6443", nodeName: "node-a"}},
		},
		{
			name: "not-ready endpoint is excluded",
			slices: []*discoveryv1.EndpointSlice{
				apiserverEndpointSlice("apiserver-abc", port6443, []discoveryv1.Endpoint{
					{Addresses: []string{"10.0.0.1"}, NodeName: stringPtr("node-a"), Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(false)}},
				}),
			},
			expected: nil,
		},
		{
			name: "endpoint with nil NodeName is skipped",
			slices: []*discoveryv1.EndpointSlice{
				apiserverEndpointSlice("apiserver-abc", port6443, []discoveryv1.Endpoint{
					{Addresses: []string{"10.0.0.1"}, Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)}},
				}),
			},
			expected: nil,
		},
		{
			name: "nil port is skipped",
			slices: []*discoveryv1.EndpointSlice{
				apiserverEndpointSlice("apiserver-abc", []discoveryv1.EndpointPort{{Port: nil}}, []discoveryv1.Endpoint{
					{Addresses: []string{"10.0.0.1"}, NodeName: stringPtr("node-a"), Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)}},
				}),
			},
			expected: nil,
		},
		{
			name: "dual-stack slices are aggregated",
			slices: []*discoveryv1.EndpointSlice{
				apiserverEndpointSlice("apiserver-ipv4", port6443, []discoveryv1.Endpoint{
					{Addresses: []string{"10.0.0.1"}, NodeName: stringPtr("node-a"), Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)}},
				}),
				apiserverEndpointSlice("apiserver-ipv6", port6443, []discoveryv1.Endpoint{
					{Addresses: []string{"fd00::1"}, NodeName: stringPtr("node-a"), Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)}},
				}),
			},
			expected: []endpointInfo{
				{hostName: "10.0.0.1", port: "6443", nodeName: "node-a"},
				{hostName: "fd00::1", port: "6443", nodeName: "node-a"},
			},
		},
		{
			name: "multiple addresses and ports expand",
			slices: []*discoveryv1.EndpointSlice{
				apiserverEndpointSlice("apiserver-abc",
					[]discoveryv1.EndpointPort{{Port: int32Ptr(6443)}, {Port: int32Ptr(8443)}},
					[]discoveryv1.Endpoint{
						{Addresses: []string{"10.0.0.1"}, NodeName: stringPtr("node-a"), Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)}},
						{Addresses: []string{"10.0.0.2"}, NodeName: stringPtr("node-b"), Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)}},
					}),
			},
			expected: []endpointInfo{
				{hostName: "10.0.0.1", port: "6443", nodeName: "node-a"},
				{hostName: "10.0.0.1", port: "8443", nodeName: "node-a"},
				{hostName: "10.0.0.2", port: "6443", nodeName: "node-b"},
				{hostName: "10.0.0.2", port: "8443", nodeName: "node-b"},
			},
		},
		{
			name:     "no slices yields no results",
			slices:   nil,
			expected: nil,
		},
		{
			name: "slice without the service-name label is ignored",
			slices: []*discoveryv1.EndpointSlice{
				func() *discoveryv1.EndpointSlice {
					s := apiserverEndpointSlice("other-abc", port6443, []discoveryv1.Endpoint{
						{Addresses: []string{"10.0.0.9"}, NodeName: stringPtr("node-x"), Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)}},
					})
					s.Labels[discoveryv1.LabelServiceName] = "something-else"
					return s
				}(),
			},
			expected: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			indexer := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
			for _, s := range tc.slices {
				if err := indexer.Add(s); err != nil {
					t.Fatal(err)
				}
			}
			c := &connectivityCheckTemplateProvider{
				endpointSliceLister: discoveryv1listers.NewEndpointSliceLister(indexer),
			}

			got, err := c.listAddressesForKubeAPIServerServiceEndpoints(nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			sortEndpointInfo(got)
			want := append([]endpointInfo(nil), tc.expected...)
			sortEndpointInfo(want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

func sortEndpointInfo(s []endpointInfo) {
	sort.Slice(s, func(i, j int) bool {
		if s[i].hostName != s[j].hostName {
			return s[i].hostName < s[j].hostName
		}
		if s[i].port != s[j].port {
			return s[i].port < s[j].port
		}
		return s[i].nodeName < s[j].nodeName
	})
}
