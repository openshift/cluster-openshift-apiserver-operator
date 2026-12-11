package configobservercontroller

import (
	"slices"

	configv1 "github.com/openshift/api/config/v1"
	"github.com/openshift/api/features"
	configinformers "github.com/openshift/client-go/config/informers/externalversions"
	operatorv1informers "github.com/openshift/client-go/operator/informers/externalversions"
	"github.com/openshift/cluster-openshift-apiserver-operator/pkg/operator/configobservation"
	"github.com/openshift/cluster-openshift-apiserver-operator/pkg/operator/configobservation/images"
	"github.com/openshift/cluster-openshift-apiserver-operator/pkg/operator/configobservation/ingresses"
	"github.com/openshift/cluster-openshift-apiserver-operator/pkg/operator/configobservation/project"
	"github.com/openshift/cluster-openshift-apiserver-operator/pkg/operator/operatorclient"
	"github.com/openshift/library-go/pkg/controller/factory"
	"github.com/openshift/library-go/pkg/operator/configobserver"
	libgoapiserver "github.com/openshift/library-go/pkg/operator/configobserver/apiserver"
	libgoetcd "github.com/openshift/library-go/pkg/operator/configobserver/etcd"
	"github.com/openshift/library-go/pkg/operator/configobserver/featuregates"
	"github.com/openshift/library-go/pkg/operator/configobserver/proxy"
	"github.com/openshift/library-go/pkg/operator/encryption/observer"
	"github.com/openshift/library-go/pkg/operator/events"
	"github.com/openshift/library-go/pkg/operator/resourcesynccontroller"
	"github.com/openshift/library-go/pkg/operator/v1helpers"
	k8sfeatures "k8s.io/apiserver/pkg/features"
	kubeinformers "k8s.io/client-go/informers"
	corev1listers "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
)

// NewConfigObserver initializes a new configuration observer.
func NewConfigObserver(
	kubeInformers kubeinformers.SharedInformerFactory,
	kubeInformersForEtcdNamespace kubeinformers.SharedInformerFactory,
	operatorClient v1helpers.OperatorClient,
	resourceSyncer resourcesynccontroller.ResourceSyncer,
	operatorConfigInformers operatorv1informers.SharedInformerFactory,
	configInformers configinformers.SharedInformerFactory,
	featureGateAccessor featuregates.FeatureGateAccess,
	eventRecorder events.Recorder,
) factory.Controller {
	c := configobserver.NewConfigObserver(
		"openshift-apiserver",
		operatorClient,
		eventRecorder,
		configobservation.Listers{
			ResourceSync:        resourceSyncer,
			APIServerLister_:    configInformers.Config().V1().APIServers().Lister(),
			ImageConfigLister:   configInformers.Config().V1().Images().Lister(),
			ProjectConfigLister: configInformers.Config().V1().Projects().Lister(),
			ProxyLister_:        configInformers.Config().V1().Proxies().Lister(),
			IngressConfigLister: configInformers.Config().V1().Ingresses().Lister(),
			// The etcd storage-URL observer reads the etcd-endpoints ConfigMap. Its legacy
			// host-etcd-2 Endpoints fallback only runs on pre-4.5 clusters and is unreachable
			// here. Feed a non-watching, empty lister so the operator no longer opens a
			// deprecated core/v1 Endpoints LIST/WATCH, while still satisfying
			// libgoetcd.EndpointsLister and letting the dead fallback fail gracefully
			// (NotFound) rather than panic. See OCPBUGS-153471.
			EndpointsLister_: corev1listers.NewEndpointsLister(cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})),
			ConfigmapLister_: kubeInformersForEtcdNamespace.Core().V1().ConfigMaps().Lister(),
			SecretLister_:    kubeInformers.Core().V1().Secrets().Lister(),
			PreRunCachesSynced: []cache.InformerSynced{
				operatorConfigInformers.Operator().V1().OpenShiftAPIServers().Informer().HasSynced,
				configInformers.Config().V1().APIServers().Informer().HasSynced,
				configInformers.Config().V1().Images().Informer().HasSynced,
				configInformers.Config().V1().Projects().Informer().HasSynced,
				configInformers.Config().V1().Proxies().Informer().HasSynced,
				configInformers.Config().V1().Ingresses().Informer().HasSynced,
				kubeInformers.Core().V1().Secrets().Informer().HasSynced,
				kubeInformersForEtcdNamespace.Core().V1().ConfigMaps().Informer().HasSynced,
			},
		},
		[]factory.Informer{operatorConfigInformers.Operator().V1().OpenShiftAPIServers().Informer()},
		images.ObserveImagestreamImportMode,
		images.ObserveInternalRegistryHostname,
		images.ObserveExternalRegistryHostnames,
		images.ObserveAllowedRegistriesForImport,
		ingresses.ObserveIngressDomain,
		libgoetcd.ObserveStorageURLs,
		func(listers configobserver.Listers, recorder events.Recorder, existingConfig map[string]interface{}) (observedConfig map[string]interface{}, errs []error) {
			featureGate, err := featureGateAccessor.CurrentFeatureGates()
			if err != nil {
				return existingConfig, append(errs, err)
			}
			if featureGate.Enabled(features.FeatureGateTLSGroupPreferences) {
				return libgoapiserver.ObserveTLSSecurityProfileWithGroupsConversion(
					listers,
					recorder,
					existingConfig,
				)
			}
			return libgoapiserver.ObserveTLSSecurityProfile(
				listers,
				recorder,
				existingConfig,
			)
		},
		project.ObserveProjectRequestMessage,
		project.ObserveProjectRequestTemplateName,
		proxy.NewProxyObserveFunc([]string{"workloadcontroller", "proxy"}),
		observer.NewEncryptionConfigObserver(operatorclient.TargetNamespace, "/var/run/secrets/encryption-config/encryption-config"),
		featuregates.NewObserveFeatureFlagsFunc(
			nil,
			nil,
			[]string{"apiServerArguments", "feature-gates"},
			newFeatureGateAccessWithWatchListDisabled(featureGateAccessor),
		),
	)

	return c
}

// newFeatureGateAccessWithWatchListDisabled wraps a FeatureGateAccess to force WatchList to be disabled.
// This is necessary because Project resource does not support WatchList.
func newFeatureGateAccessWithWatchListDisabled(featureGateAccess featuregates.FeatureGateAccess) featuregates.FeatureGateAccess {
	return &featureGateAccessWithWatchListDisabled{
		FeatureGateAccess: featureGateAccess,
	}
}

type featureGateAccessWithWatchListDisabled struct {
	featuregates.FeatureGateAccess
}

func (f *featureGateAccessWithWatchListDisabled) CurrentFeatureGates() (featuregates.FeatureGate, error) {
	fg, err := f.FeatureGateAccess.CurrentFeatureGates()
	if err != nil {
		return nil, err
	}
	return &featureGateWithWatchListDisabled{FeatureGate: fg}, nil
}

// featureGateWithWatchListDisabled wraps a FeatureGate to force WatchList.Enabled() to return false
type featureGateWithWatchListDisabled struct {
	featuregates.FeatureGate
}

func (f *featureGateWithWatchListDisabled) Enabled(key configv1.FeatureGateName) bool {
	if key == configv1.FeatureGateName(k8sfeatures.WatchList) {
		return false
	}
	return f.FeatureGate.Enabled(key)
}

func (f *featureGateWithWatchListDisabled) KnownFeatures() []configv1.FeatureGateName {
	knownFeatures := f.FeatureGate.KnownFeatures()
	watchListName := configv1.FeatureGateName(k8sfeatures.WatchList)

	if slices.Contains(knownFeatures, watchListName) {
		return knownFeatures
	}

	return append(knownFeatures, watchListName)
}
