package e2e_encryption_rotation

import (
	"context"
	"fmt"
	"testing"

	g "github.com/onsi/ginkgo/v2"
	"github.com/stretchr/testify/require"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/rand"

	configv1 "github.com/openshift/api/config/v1"
	operatorv1client "github.com/openshift/client-go/operator/clientset/versioned/typed/operator/v1"
	"github.com/openshift/cluster-openshift-apiserver-operator/pkg/operator/operatorclient"
	operatorencryption "github.com/openshift/cluster-openshift-apiserver-operator/test/library/encryption"
	librarygo "github.com/openshift/library-go/test/library"
	library "github.com/openshift/library-go/test/library/encryption"
)

var _ = g.Describe("[sig-openshift-apiserver] cluster-openshift-apiserver-operator", func() {
	g.It("TestEncryptionRotation [Serial][Timeout:240m][Suite:encryption-rotation]", func(ctx context.Context) {
		testEncryptionRotation(ctx, g.GinkgoTB())
	})
})

// testEncryptionRotation first encrypts data with aescbc key
// then it forces a key rotation by setting the "encyrption.Reason" in the operator's configuration file
func testEncryptionRotation(ctx context.Context, t testing.TB) {
	encType := operatorencryption.EncryptionTypeFromEnv(t)
	t.Logf("encryption type: %s\n", encType)

	cs := library.GetClients(t)

	ns := fmt.Sprintf("test-encryption-on-off-%s", rand.String(4))
	_, err := cs.Kube.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{})
	require.NoError(t, err)
	defer cs.Kube.CoreV1().Namespaces().Delete(ctx, ns, metav1.DeleteOptions{})

	kubeConfig, err := librarygo.NewClientConfigForTest()
	require.NoError(t, err)
	operatorClient, err := operatorv1client.NewForConfig(kubeConfig)
	require.NoError(t, err)

	updateUnsupportedConfig := func(raw []byte) error {
		apiServerOperator, err := operatorClient.OpenShiftAPIServers().Get(ctx, "cluster", metav1.GetOptions{})
		if err != nil {
			return err
		}
		apiServerOperator.Spec.UnsupportedConfigOverrides.Raw = raw
		_, err = operatorClient.OpenShiftAPIServers().Update(ctx, apiServerOperator, metav1.UpdateOptions{})
		return err
	}

	library.TestEncryptionRotation(ctx, t, library.RotationScenario{
		BasicScenario: library.BasicScenario{
			Namespace:                       operatorclient.GlobalMachineSpecifiedConfigNamespace,
			LabelSelector:                   "encryption.apiserver.operator.openshift.io/component" + "=" + operatorclient.TargetNamespace,
			EncryptionConfigSecretName:      fmt.Sprintf("encryption-config-%s", operatorclient.TargetNamespace),
			EncryptionConfigSecretNamespace: operatorclient.GlobalMachineSpecifiedConfigNamespace,
			OperatorNamespace:               operatorclient.OperatorNamespace,
			TargetGRs:                       library.WellKnownOASTargetGRs,
			AssertFunc:                      library.AssertWellKnownRoutes,
		},
		CreateResourceFunc: func(t testing.TB, _ library.ClientSet, _ string) runtime.Object {
			return library.CreateAndStoreWellKnownRouteOfLife(ctx, t, library.GetClients(t), ns)
		},
		GetRawResourceFunc: func(t testing.TB, clientSet library.ClientSet, _ string) string {
			return library.GetRawWellKnownRouteOfLife(t, clientSet, ns)
		},
		ForceRotationFunc:           library.StaticEncryptionForceRotation(updateUnsupportedConfig),
		WaitForRotationCompleteFunc: library.WaitForNextEncryptionKeyRotation(),
		EncryptionProvider:          library.EncryptionProvider{APIServerEncryption: configv1.APIServerEncryption{Type: encType}},
	})
}
