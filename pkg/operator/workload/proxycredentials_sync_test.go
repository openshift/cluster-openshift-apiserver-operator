package workload

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	configv1 "github.com/openshift/api/config/v1"
	operatorv1 "github.com/openshift/api/operator/v1"
	configfake "github.com/openshift/client-go/config/clientset/versioned/fake"
	configlistersv1 "github.com/openshift/client-go/config/listers/config/v1"
	operatorfake "github.com/openshift/client-go/operator/clientset/versioned/fake"

	"github.com/openshift/cluster-openshift-apiserver-operator/pkg/operator/operatorclient"
	"github.com/openshift/cluster-openshift-apiserver-operator/pkg/operator/proxycredentials"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/cache"

	"github.com/openshift/library-go/pkg/controller/factory"
	"github.com/openshift/library-go/pkg/operator/configobserver/featuregates"
	"github.com/openshift/library-go/pkg/operator/events"
	"github.com/openshift/library-go/pkg/operator/status"
	operatorv1helpers "github.com/openshift/library-go/pkg/operator/v1helpers"
	clocktesting "k8s.io/utils/clock/testing"
)

func observedConfigWithProxy(t *testing.T, extra map[string]interface{}) runtime.RawExtension {
	t.Helper()
	wc := map[string]interface{}{
		"proxy": map[string]interface{}{
			"HTTP_PROXY":  "http://inline-user:inline-pass@proxy.example.com:3128",
			"HTTPS_PROXY": "https://inline-user:inline-pass@proxy.example.com:3128",
			"NO_PROXY":    ".cluster.local",
		},
	}
	for k, v := range extra {
		wc[k] = v
	}
	raw, err := json.Marshal(map[string]interface{}{
		"storageConfig":      map[string]interface{}{"urls": []string{"https://10.0.131.191:2379"}},
		"workloadcontroller": wc,
	})
	if err != nil {
		t.Fatalf("failed to marshal observed config: %v", err)
	}
	return runtime.RawExtension{Raw: raw}
}

func setupProxyCredentialsWorkload(t *testing.T, observedConfig runtime.RawExtension, extraObjects ...runtime.Object) (*OpenShiftAPIServerWorkload, *fake.Clientset) {
	t.Helper()

	objects := []runtime.Object{
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "serving-cert", Namespace: "openshift-apiserver"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "etcd-client", Namespace: operatorclient.GlobalUserSpecifiedConfigNamespace}},
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "apiserver",
				Namespace: "openshift-apiserver",
			},
			Status: appsv1.DeploymentStatus{AvailableReplicas: 100},
		},
	}
	objects = append(objects, extraObjects...)

	fakeKubeClient := fake.NewSimpleClientset(objects...)

	operatorConfig := &operatorv1.OpenShiftAPIServer{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
		Spec: operatorv1.OpenShiftAPIServerSpec{
			OperatorSpec: operatorv1.OperatorSpec{ObservedConfig: observedConfig},
		},
	}
	apiServiceOperatorClient := operatorfake.NewSimpleClientset(operatorConfig)
	openshiftConfigClient := configfake.NewSimpleClientset(
		&configv1.ClusterVersion{ObjectMeta: metav1.ObjectMeta{Name: "version"}},
		&configv1.Image{ObjectMeta: metav1.ObjectMeta{Name: "cluster"}},
	)
	fakeOperatorClient := operatorv1helpers.NewFakeOperatorClient(&operatorv1.OperatorSpec{ManagementState: operatorv1.Managed}, &operatorv1.OperatorStatus{}, nil)
	indexer := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})
	_ = indexer.Add(&configv1.ClusterVersion{ObjectMeta: metav1.ObjectMeta{Name: "version"}})

	target := &OpenShiftAPIServerWorkload{
		kubeClient:                fakeKubeClient,
		operatorClient:            fakeOperatorClient,
		operatorConfigClient:      apiServiceOperatorClient.OperatorV1(),
		openshiftConfigClient:     openshiftConfigClient.ConfigV1(),
		clusterVersionLister:      configlistersv1.NewClusterVersionLister(indexer),
		versionRecorder:           status.NewVersionGetter(),
		countNodes:                fakeCountNodes,
		ensureAtMostOnePodPerNode: func(spec *appsv1.DeploymentSpec, componentName string) error { return nil },
		featureGateAccessor:       featuregates.NewHardcodedFeatureGateAccessForTesting(nil, nil, make(chan struct{}), nil),
	}
	return target, fakeKubeClient
}

func TestSyncSecretBackedMode(t *testing.T) {
	localSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: proxycredentials.TargetSecretName, Namespace: operatorclient.TargetNamespace, ResourceVersion: "4242"},
		Type:       corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			"httpProxy":  []byte("http://user:pass@proxy.example.com:3128"),
			"httpsProxy": []byte("https://user:pass@proxy.example.com:3128"),
			"noProxy":    []byte(".cluster.local"),
		},
	}
	observedConfig := observedConfigWithProxy(t, map[string]interface{}{"proxyCredentialsSecret": "proxy-credentials"})
	target, fakeKubeClient := setupProxyCredentialsWorkload(t, observedConfig, localSecret)

	syncCtx := factory.NewSyncContext("TestSyncSecretBackedMode", events.NewInMemoryRecorder("test", clocktesting.NewFakePassiveClock(time.Now())))
	if _, _, errs := target.Sync(context.Background(), syncCtx); len(errs) > 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}

	deployment, err := fakeKubeClient.AppsV1().Deployments(operatorclient.TargetNamespace).Get(context.Background(), "apiserver", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to get deployment: %v", err)
	}

	if got := deployment.Spec.Template.Annotations[proxycredentials.ResourceVersionAnnotation]; got != "4242" {
		t.Fatalf("expected pod template annotation %q=4242, got %q", proxycredentials.ResourceVersionAnnotation, got)
	}

	for _, container := range deployment.Spec.Template.Spec.Containers {
		var httpProxyEnv, httpsProxyEnv, noProxyEnv *corev1.EnvVar
		for i, env := range container.Env {
			switch env.Name {
			case "HTTP_PROXY":
				httpProxyEnv = &container.Env[i]
			case "HTTPS_PROXY":
				httpsProxyEnv = &container.Env[i]
			case "NO_PROXY":
				noProxyEnv = &container.Env[i]
			}
			if env.Value != "" && env.ValueFrom == nil {
				switch env.Name {
				case "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy":
					t.Fatalf("container %q has inline proxy env %q in secret-backed mode", container.Name, env.Name)
				}
			}
		}
		for _, env := range []*corev1.EnvVar{httpProxyEnv, httpsProxyEnv, noProxyEnv} {
			if env == nil {
				t.Fatalf("container %q is missing a proxy env var in secret-backed mode", container.Name)
			}
			if env.ValueFrom == nil || env.ValueFrom.SecretKeyRef == nil {
				t.Fatalf("container %q proxy env %q does not use secretKeyRef", container.Name, env.Name)
			}
			if env.ValueFrom.SecretKeyRef.Name != proxycredentials.TargetSecretName {
				t.Fatalf("container %q proxy env %q references secret %q, expected %q", container.Name, env.Name, env.ValueFrom.SecretKeyRef.Name, proxycredentials.TargetSecretName)
			}
		}
		if httpProxyEnv.ValueFrom.SecretKeyRef.Key != proxycredentials.ManagedHTTPProxyKey {
			t.Fatalf("HTTP_PROXY references key %q, expected %q", httpProxyEnv.ValueFrom.SecretKeyRef.Key, proxycredentials.ManagedHTTPProxyKey)
		}
		if httpsProxyEnv.ValueFrom.SecretKeyRef.Key != proxycredentials.ManagedHTTPSProxyKey {
			t.Fatalf("HTTPS_PROXY references key %q, expected %q", httpsProxyEnv.ValueFrom.SecretKeyRef.Key, proxycredentials.ManagedHTTPSProxyKey)
		}
		if noProxyEnv.ValueFrom.SecretKeyRef.Key != proxycredentials.ManagedNoProxyKey {
			t.Fatalf("NO_PROXY references key %q, expected %q", noProxyEnv.ValueFrom.SecretKeyRef.Key, proxycredentials.ManagedNoProxyKey)
		}
	}
}

func TestSyncSecretBackedModeMissingLocalSecret(t *testing.T) {
	observedConfig := observedConfigWithProxy(t, map[string]interface{}{"proxyCredentialsSecret": "proxy-credentials"})
	target, _ := setupProxyCredentialsWorkload(t, observedConfig) // no local proxy-credentials Secret

	syncCtx := factory.NewSyncContext("TestSyncSecretBackedModeMissingLocalSecret", events.NewInMemoryRecorder("test", clocktesting.NewFakePassiveClock(time.Now())))
	_, _, errs := target.Sync(context.Background(), syncCtx)
	if len(errs) == 0 {
		t.Fatal("expected an error when the local proxy-credentials Secret is not synced yet")
	}
}

func TestSyncLegacyMode(t *testing.T) {
	observedConfig := observedConfigWithProxy(t, nil)
	target, fakeKubeClient := setupProxyCredentialsWorkload(t, observedConfig)

	syncCtx := factory.NewSyncContext("TestSyncLegacyMode", events.NewInMemoryRecorder("test", clocktesting.NewFakePassiveClock(time.Now())))
	if _, _, errs := target.Sync(context.Background(), syncCtx); len(errs) > 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}

	deployment, err := fakeKubeClient.AppsV1().Deployments(operatorclient.TargetNamespace).Get(context.Background(), "apiserver", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to get deployment: %v", err)
	}

	if _, ok := deployment.Spec.Template.Annotations[proxycredentials.ResourceVersionAnnotation]; ok {
		t.Fatalf("expected no proxy-credentials resourceVersion annotation in legacy mode")
	}
	for _, container := range deployment.Spec.Template.Spec.Containers {
		envs := map[string]string{}
		for _, env := range container.Env {
			if env.ValueFrom != nil && env.ValueFrom.SecretKeyRef != nil && env.ValueFrom.SecretKeyRef.Name == proxycredentials.TargetSecretName {
				t.Fatalf("container %q uses secretKeyRef proxy env %q in legacy mode", container.Name, env.Name)
			}
			envs[env.Name] = env.Value
		}
		if envs["HTTP_PROXY"] != "http://inline-user:inline-pass@proxy.example.com:3128" {
			t.Fatalf("container %q expected inline HTTP_PROXY, got %q", container.Name, envs["HTTP_PROXY"])
		}
	}
}
