package proxycredentials

import (
	"context"
	"fmt"
	"reflect"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	configinformers "github.com/openshift/client-go/config/informers/externalversions"
	configlistersv1 "github.com/openshift/client-go/config/listers/config/v1"

	"k8s.io/client-go/kubernetes"
	corelisterv1 "k8s.io/client-go/listers/core/v1"

	"github.com/openshift/library-go/pkg/controller/factory"
	"github.com/openshift/library-go/pkg/operator/events"
	"github.com/openshift/library-go/pkg/operator/v1helpers"

	"github.com/openshift/cluster-openshift-apiserver-operator/pkg/operator/operatorclient"
)

// SyncController syncs the managed proxy credentials Secret published by the
// cluster-network-operator into the operator's target namespace under the
// fixed name "proxy-credentials", so the workload can reference it with
// required secretKeyRef entries.
//
// In Secret-backed mode (Proxy.status.credentialsSecret set) the managed
// Secret is copied; all three keys must be present, possibly with empty
// values. If the source is unavailable or malformed, the last synced copy is
// retained and an error is returned.
//
// In legacy mode (reference unset) the local copy is deleted, but only after
// the target apiserver Deployment no longer references it; until then the
// last synced copy is kept so that pods that selected Secret-backed mode can
// still start.
type SyncController struct {
	name string

	proxyLister        configlistersv1.ProxyLister
	sourceSecretLister corelisterv1.SecretLister
	targetSecretLister corelisterv1.SecretLister

	kubeClient kubernetes.Interface

	syncContext factory.SyncContext
	runFn       func(ctx context.Context, workers int)
}

// NewSyncController creates a new SyncController. kubeInformersForNamespaces
// must cover openshift-config-managed and the target namespace.
func NewSyncController(
	configInformers configinformers.SharedInformerFactory,
	kubeInformersForNamespaces v1helpers.KubeInformersForNamespaces,
	kubeClient kubernetes.Interface,
	eventRecorder events.Recorder,
) *SyncController {
	for _, namespace := range []string{operatorclient.GlobalMachineSpecifiedConfigNamespace, operatorclient.TargetNamespace} {
		if !kubeInformersForNamespaces.Namespaces().Has(namespace) {
			// NewKubeInformersForNamespaces is variadic over namespaces, so
			// this indicates a programming error, not a runtime condition.
			panic(fmt.Sprintf("kube informers do not cover namespace %q", namespace))
		}
	}

	c := &SyncController{
		name:               "openshift-apiserver-proxy-credentials-sync",
		proxyLister:        configInformers.Config().V1().Proxies().Lister(),
		sourceSecretLister: kubeInformersForNamespaces.InformersFor(operatorclient.GlobalMachineSpecifiedConfigNamespace).Core().V1().Secrets().Lister(),
		targetSecretLister: kubeInformersForNamespaces.InformersFor(operatorclient.TargetNamespace).Core().V1().Secrets().Lister(),
		kubeClient:         kubeClient,
	}
	c.syncContext = factory.NewSyncContext(c.name, eventRecorder.WithComponentSuffix("proxy-credentials-sync-controller"))

	sourceInformer := kubeInformersForNamespaces.InformersFor(operatorclient.GlobalMachineSpecifiedConfigNamespace).Core().V1().Secrets().Informer()
	targetInformer := kubeInformersForNamespaces.InformersFor(operatorclient.TargetNamespace).Core().V1().Secrets().Informer()
	proxyInformer := configInformers.Config().V1().Proxies().Informer()

	f := factory.New().
		WithSync(c.Sync).
		WithSyncContext(c.syncContext).
		WithInformers(proxyInformer, sourceInformer, targetInformer).
		ResyncEvery(time.Minute).
		ToController(
			c.name,
			eventRecorder.WithComponentSuffix("proxy-credentials-sync-controller"),
		)
	c.runFn = f.Run

	return c
}

// Name returns the controller name.
func (c *SyncController) Name() string { return c.name }

// Run starts the controller.
func (c *SyncController) Run(ctx context.Context, workers int) { c.runFn(ctx, workers) }

// Sync synchronizes the local proxy-credentials Secret with the configuration
// selected by Proxy.status, or cleans it up once it is no longer referenced.
func (c *SyncController) Sync(ctx context.Context, syncCtx factory.SyncContext) error {
	proxyObj, err := c.proxyLister.Get("cluster")
	if err != nil {
		return err
	}

	_, sourceName, ok := SourceSecretLocation(proxyObj)
	if !ok {
		return c.cleanupLegacy(ctx, syncCtx)
	}
	return c.syncSecretBacked(ctx, syncCtx, sourceName)
}

func (c *SyncController) syncSecretBacked(ctx context.Context, syncCtx factory.SyncContext, sourceName string) error {
	source, err := c.sourceSecretLister.Secrets(operatorclient.GlobalMachineSpecifiedConfigNamespace).Get(sourceName)
	if apierrors.IsNotFound(err) {
		// Retain the last synced copy; the workload selected against the
		// reference keeps working until a replacement can be synced.
		return fmt.Errorf("managed proxy credentials Secret %q in namespace %q not found; keeping last synced copy", sourceName, operatorclient.GlobalMachineSpecifiedConfigNamespace)
	}
	if err != nil {
		return err
	}

	data := map[string][]byte{}
	for _, key := range []string{ManagedHTTPProxyKey, ManagedHTTPSProxyKey, ManagedNoProxyKey} {
		value, ok := source.Data[key]
		if !ok {
			return fmt.Errorf("managed proxy credentials Secret %q in namespace %q is missing required key %q; keeping last synced copy", sourceName, operatorclient.GlobalMachineSpecifiedConfigNamespace, key)
		}
		data[key] = value
	}

	existing, err := c.targetSecretLister.Secrets(operatorclient.TargetNamespace).Get(TargetSecretName)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}

	if equalSecretData(existing, data) {
		return nil
	}

	if existing == nil {
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      TargetSecretName,
				Namespace: operatorclient.TargetNamespace,
				Labels: map[string]string{
					"app.kubernetes.io/part-of": "openshift-apiserver",
					"openshift.io/component":    "proxy-credentials",
				},
			},
			Type: corev1.SecretTypeOpaque,
			Data: data,
		}
		if _, err := c.kubeClient.CoreV1().Secrets(operatorclient.TargetNamespace).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
			return err
		}
		syncCtx.Recorder().Eventf("ProxyCredentialsSynced", "Synced managed proxy credentials Secret %q/%s to %q/%s", operatorclient.GlobalMachineSpecifiedConfigNamespace, sourceName, operatorclient.TargetNamespace, TargetSecretName)
		return nil
	}

	updated := existing.DeepCopy()
	updated.Type = corev1.SecretTypeOpaque
	updated.Data = data
	updated.StringData = nil
	if _, err := c.kubeClient.CoreV1().Secrets(operatorclient.TargetNamespace).Update(ctx, updated, metav1.UpdateOptions{}); err != nil {
		return err
	}
	syncCtx.Recorder().Eventf("ProxyCredentialsSynced", "Updated local copy of managed proxy credentials Secret to match %q/%s", operatorclient.GlobalMachineSpecifiedConfigNamespace, sourceName)
	return nil
}

func (c *SyncController) cleanupLegacy(ctx context.Context, syncCtx factory.SyncContext) error {
	_, err := c.targetSecretLister.Secrets(operatorclient.TargetNamespace).Get(TargetSecretName)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}

	referenced, err := deploymentReferencesSecret(ctx, c.kubeClient, "apiserver", operatorclient.TargetNamespace, TargetSecretName)
	if err != nil {
		return err
	}
	if referenced {
		// Keep the local copy until the workload has rolled out without it.
		return nil
	}
	if err := c.kubeClient.CoreV1().Secrets(operatorclient.TargetNamespace).Delete(ctx, TargetSecretName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	syncCtx.Recorder().Eventf("ProxyCredentialsRemoved", "Proxy.status no longer selects a managed proxy credentials Secret; removed local copy %q/%s", operatorclient.TargetNamespace, TargetSecretName)
	return nil
}

func equalSecretData(secret *corev1.Secret, data map[string][]byte) bool {
	if secret == nil {
		return false
	}
	if secret.Type != corev1.SecretTypeOpaque {
		return false
	}
	filtered := map[string][]byte{}
	for _, key := range []string{ManagedHTTPProxyKey, ManagedHTTPSProxyKey, ManagedNoProxyKey} {
		if value, ok := secret.Data[key]; ok {
			filtered[key] = value
		}
	}
	return reflect.DeepEqual(filtered, data)
}

func deploymentReferencesSecret(ctx context.Context, kubeClient kubernetes.Interface, deploymentName, namespace, secretName string) (bool, error) {
	deployment, err := kubeClient.AppsV1().Deployments(namespace).Get(ctx, deploymentName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	envReferencesSecret := func(env corev1.EnvVar) bool {
		return env.ValueFrom != nil && env.ValueFrom.SecretKeyRef != nil && env.ValueFrom.SecretKeyRef.Name == secretName
	}
	for _, containers := range [][]corev1.Container{deployment.Spec.Template.Spec.InitContainers, deployment.Spec.Template.Spec.Containers} {
		for _, container := range containers {
			for _, env := range container.Env {
				if envReferencesSecret(env) {
					return true, nil
				}
			}
		}
	}
	return false, nil
}
