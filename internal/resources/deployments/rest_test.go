package deployments

import (
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/GuionAI/cloudnative-supabase/internal/resources/services"
)

func TestRestHealthProbesAndService(t *testing.T) {
	project := newTestProject(testNamespace)
	container := BuildRestDeployment(project, newTestSecretNames()).Spec.Template.Spec.Containers[0]
	adminEnv := map[string]string{}
	for _, env := range container.Env {
		if env.Name == "PGRST_ADMIN_SERVER_HOST" || env.Name == "PGRST_ADMIN_SERVER_PORT" {
			if _, duplicate := adminEnv[env.Name]; duplicate || env.ValueFrom != nil {
				t.Fatalf("invalid admin configuration: %#v", env)
			}
			adminEnv[env.Name] = env.Value
		}
	}
	if want := (map[string]string{"PGRST_ADMIN_SERVER_HOST": "127.0.0.1", "PGRST_ADMIN_SERVER_PORT": "3001"}); !reflect.DeepEqual(adminEnv, want) {
		t.Fatalf("admin configuration = %#v, want %#v", adminEnv, want)
	}
	wantReady := &corev1.Probe{
		ProbeHandler:        corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"postgrest", "--ready"}}},
		InitialDelaySeconds: 5, PeriodSeconds: 5, TimeoutSeconds: 3, FailureThreshold: 3,
	}
	if !reflect.DeepEqual(container.ReadinessProbe, wantReady) {
		t.Errorf("readiness probe = %#v, want %#v", container.ReadinessProbe, wantReady)
	}
	wantLive := &corev1.Probe{
		ProbeHandler:        corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(3000)}},
		InitialDelaySeconds: 10, PeriodSeconds: 10, TimeoutSeconds: 5, FailureThreshold: 3,
	}
	if !reflect.DeepEqual(container.LivenessProbe, wantLive) {
		t.Errorf("liveness probe = %#v, want %#v", container.LivenessProbe, wantLive)
	}
	service := services.BuildRestService(project)
	if len(container.Ports) != 1 || container.Ports[0].ContainerPort != 3000 ||
		len(service.Spec.Ports) != 1 || service.Spec.Ports[0].Port != 3000 || service.Spec.Ports[0].TargetPort != intstr.FromInt32(3000) {
		t.Errorf("container ports = %#v, service ports = %#v; want data port 3000 only", container.Ports, service.Spec.Ports)
	}
}
