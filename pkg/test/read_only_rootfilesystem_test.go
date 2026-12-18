package test

import (
	"os"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/ghodss/yaml"
	"github.com/openshift/cluster-openshift-apiserver-operator/pkg/operator/v311_00_assets"
)

func TestOpenShiftAPIServerDeploymentsUseReadOnlyRootFilesystem(t *testing.T) {
	operatorManifest, err := os.ReadFile("../../manifests/07_deployment.yaml")
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name              string
		manifest          []byte
		mainContainerName string
		usesCATrustMount  bool
		tmpContainers     []string
	}{
		{
			name:              "operator",
			manifest:          operatorManifest,
			mainContainerName: "openshift-apiserver-operator",
			tmpContainers:     []string{"openshift-apiserver-operator"},
		},
		{
			name:              "apiserver",
			manifest:          v311_00_assets.MustAsset("v3.11.0/openshift-apiserver/deploy.yaml"),
			mainContainerName: "openshift-apiserver",
			usesCATrustMount:  true,
			tmpContainers:     []string{"openshift-apiserver-check-endpoints"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var deployment appsv1.Deployment
			if err := yaml.Unmarshal(tt.manifest, &deployment); err != nil {
				t.Fatalf("failed to decode deployment: %v", err)
			}

			podSpec := deployment.Spec.Template.Spec
			if len(podSpec.Containers) == 0 {
				t.Fatal("deployment has no containers")
			}
			for _, container := range append(podSpec.InitContainers, podSpec.Containers...) {
				assertReadOnlyRootFilesystem(t, container)
			}
			for _, containerName := range tt.tmpContainers {
				assertWritableTmpVolume(t, podSpec, containerName)
			}

			if !tt.usesCATrustMount {
				return
			}
			caTrustVolumeFound := false
			for _, volume := range podSpec.Volumes {
				if volume.Name == "ca-trust-pem" && volume.EmptyDir != nil {
					caTrustVolumeFound = true
					break
				}
			}
			if !caTrustVolumeFound {
				t.Fatal("deployment has no writable CA trust volume")
			}

			assertVolumeMount(t, podSpec.InitContainers, "prepare-ca-trust-bundle", "ca-trust-pem", "/var/run/ca-trust/pem")
			assertVolumeMount(t, podSpec.Containers, tt.mainContainerName, "ca-trust-pem", "/etc/pki/ca-trust/extracted/pem")
		})
	}
}

func assertWritableTmpVolume(t *testing.T, podSpec corev1.PodSpec, containerName string) {
	t.Helper()
	for _, volume := range podSpec.Volumes {
		if volume.Name != "tmp" || volume.EmptyDir == nil {
			continue
		}
		for _, container := range podSpec.Containers {
			if container.Name != containerName {
				continue
			}
			for _, mount := range container.VolumeMounts {
				if mount.Name == "tmp" && mount.MountPath == "/tmp" && !mount.ReadOnly {
					return
				}
			}
			t.Fatalf("container %q has no writable /tmp mount", containerName)
		}
		t.Fatalf("container %q was not found", containerName)
	}
	t.Fatal("deployment has no emptyDir volume mounted writable at /tmp")
}

func assertReadOnlyRootFilesystem(t *testing.T, container corev1.Container) {
	t.Helper()
	if container.SecurityContext == nil || container.SecurityContext.ReadOnlyRootFilesystem == nil || !*container.SecurityContext.ReadOnlyRootFilesystem {
		t.Errorf("container %q does not have readOnlyRootFilesystem enabled", container.Name)
	}
}

func assertVolumeMount(t *testing.T, containers []corev1.Container, containerName, volumeName, mountPath string) {
	t.Helper()
	for _, container := range containers {
		if container.Name != containerName {
			continue
		}
		for _, mount := range container.VolumeMounts {
			if mount.Name == volumeName && mount.MountPath == mountPath {
				return
			}
		}
		t.Fatalf("container %q does not mount volume %q at %q", containerName, volumeName, mountPath)
	}
	t.Fatalf("container %q was not found", containerName)
}
