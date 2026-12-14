// Package proxycredentials implements the openshift-apiserver operator side of
// the secret-based proxy credentials feature.
//
// When Proxy.status.credentialsSecret is set, the cluster-network-operator
// publishes the validated proxy configuration to a managed Secret in
// openshift-config-managed. This package
//   - observes that selection and records it in observedConfig,
//   - syncs the managed Secret into the target namespace under the fixed
//     name "proxy-credentials", retaining the last synced copy when the
//     source is unavailable, and
//   - renders required secretKeyRef env vars onto the workload pods so that
//     new pods cannot start without the Secret.
//
// Credentials are never copied into observedConfig or into pod specs; only
// the managed Secret's resourceVersion is used in a pod-template annotation
// to trigger rollouts on rotation.
package proxycredentials

const (
	// TargetSecretName is the fixed name of the local copy of the managed
	// proxy credentials Secret in the operator's target namespace.
	TargetSecretName = "proxy-credentials"

	// managedSecretKeys are the keys the managed Secret must carry. All
	// three are required, even when a value is empty.
	ManagedHTTPProxyKey  = "httpProxy"
	ManagedHTTPSProxyKey = "httpsProxy"
	ManagedNoProxyKey    = "noProxy"

	// ObservedConfigModePath is the observedConfig path holding the name of
	// the managed Secret selected by Proxy.status when Secret-backed mode is
	// active. Its presence marks Secret-backed mode.
	ObservedConfigModePath = "workloadcontroller"
	ObservedConfigModeKey  = "proxyCredentialsSecret"

	// ResourceVersionAnnotation is set on the pod template (and the pod
	// template only) to the resourceVersion of the local copy of the managed
	// Secret. It triggers a rollout on rotation without hashing the Secret
	// contents.
	ResourceVersionAnnotation = "operator.openshift.io/dep-proxy-credentials-resourceversion"
)
