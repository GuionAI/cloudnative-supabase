/*
Copyright 2026 GuionAI.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package deployments

import (
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	supabasev1alpha1 "github.com/GuionAI/cloudnative-supabase/api/v1alpha1"
	"github.com/GuionAI/cloudnative-supabase/internal/resources/cnpg"
	"github.com/GuionAI/cloudnative-supabase/internal/resources/common"
	"github.com/GuionAI/cloudnative-supabase/internal/resources/configmaps"
	"github.com/GuionAI/cloudnative-supabase/internal/resources/defaults"
)

const (
	// RestComponentName is the name of the rest component
	RestComponentName = "rest"

	// RestPort is the port PostgREST listens on
	RestPort = 3000
)

// RestDeploymentName returns the rest deployment name
func RestDeploymentName(project *supabasev1alpha1.SupabaseProject) string {
	return project.Name + "-rest"
}

// BuildRestDeployment creates the PostgREST deployment
func BuildRestDeployment(project *supabasev1alpha1.SupabaseProject, secretNames *supabasev1alpha1.SecretNamesStatus) *appsv1.Deployment {
	spec := &project.Spec.Rest
	name := RestDeploymentName(project)
	dbHost := cnpg.ClusterRWServiceName(project)

	// Determine image tag
	imageTag := defaults.RestTag
	if spec.ImageTag != "" {
		imageTag = spec.ImageTag
	}

	// Determine schemas
	schemas := []string{"public"}
	if len(spec.Schemas) > 0 {
		schemas = spec.Schemas
	}

	replicas := NormalizeReplicas(spec.Replicas)

	env := BuildDatabaseEnv(dbHost)
	env = append(env,
		// PostgREST configuration
		corev1.EnvVar{Name: "PGRST_DB_SCHEMAS", Value: strings.Join(schemas, ",")},
		corev1.EnvVar{Name: "PGRST_DB_ANON_ROLE", Value: "anon"},
		corev1.EnvVar{Name: "PGRST_DB_USE_LEGACY_GUCS", Value: "false"},
		corev1.EnvVar{Name: "PGRST_APP_SETTINGS_JWT_EXP", Value: fmt.Sprintf("%d", common.GetAccessTokenExpiration(project))},
		// The admin server also exposes schema cache and metrics endpoints.
		corev1.EnvVar{Name: "PGRST_ADMIN_SERVER_HOST", Value: "127.0.0.1"},
		corev1.EnvVar{Name: "PGRST_ADMIN_SERVER_PORT", Value: "3001"},

		// Database credentials
		corev1.EnvVar{
			Name: "DB_USER",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: secretNames.Authenticator,
					},
					Key: "username",
				},
			},
		},
		corev1.EnvVar{
			Name: "DB_PASSWORD",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: secretNames.Authenticator,
					},
					Key: "password",
				},
			},
		},

		// PostgREST receives only the public verifier projection. The ConfigMap is
		// generated from the externally managed signing key and never contains
		// private material or a shared HMAC secret.
		corev1.EnvVar{
			Name: "PGRST_JWT_SECRET",
			ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: common.JWKSConfigMapName(project)},
				Key:                  configmaps.JWKSDataKey,
			}},
		},
		corev1.EnvVar{
			Name:  "PGRST_JWT_ALG",
			Value: "ES256",
		},

		// Database URI (constructed from env vars)
		corev1.EnvVar{
			Name:  "PGRST_DB_URI",
			Value: "$(DB_DRIVER)://$(DB_USER):$(DB_PASSWORD)@$(DB_HOST):$(DB_PORT)/$(DB_NAME)?sslmode=$(DB_SSL)",
		},
	)

	liveness := BuildLivenessProbe("/", RestPort)
	liveness.ProbeHandler = corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(RestPort)}}
	readiness := BuildReadinessProbe("/", RestPort)
	readiness.ProbeHandler = corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"postgrest", "--ready"}}}

	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   project.Namespace,
			Labels:      common.ComponentLabels(project, RestComponentName),
			Annotations: common.ReloaderAnnotations(),
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{
				MatchLabels: common.SelectorLabels(project, RestComponentName),
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      common.ComponentLabels(project, RestComponentName),
					Annotations: common.ReloaderAnnotations(),
				},
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						buildRestDBInitContainer(secretNames, dbHost),
					},
					Containers: []corev1.Container{
						{
							Name:            RestComponentName,
							Image:           fmt.Sprintf("%s:%s", defaults.RestImage, imageTag),
							ImagePullPolicy: corev1.PullIfNotPresent,
							Env:             env,
							Ports: []corev1.ContainerPort{
								{
									Name:          "http",
									ContainerPort: RestPort,
									Protocol:      corev1.ProtocolTCP,
								},
							},
							LivenessProbe:  liveness,
							ReadinessProbe: readiness,
							Resources:      spec.Resources,
						},
					},
				},
			},
		},
	}

	AddImagePullSecrets(&deployment.Spec.Template.Spec, project)

	return deployment
}

// buildRestDBInitContainer creates the init container that waits for the database
func buildRestDBInitContainer(secretNames *supabasev1alpha1.SecretNamesStatus, dbHost string) corev1.Container {
	return corev1.Container{
		Name:            "init-db",
		Image:           "postgres:15-alpine",
		ImagePullPolicy: corev1.PullIfNotPresent,
		Env: []corev1.EnvVar{
			{Name: "DB_HOST", Value: dbHost},
			{Name: "DB_PORT", Value: "5432"},
			{
				Name: "DB_USER",
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: secretNames.Authenticator,
						},
						Key: "username",
					},
				},
			},
		},
		Command: []string{"/bin/sh", "-c"},
		Args: []string{
			`until pg_isready -h $(DB_HOST) -p $(DB_PORT) -U $(DB_USER); do
echo "Waiting for database to start..."
sleep 2
done
echo "Database is ready"`,
		},
	}
}
