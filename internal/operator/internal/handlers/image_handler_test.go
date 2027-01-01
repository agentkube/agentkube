package handlers

import (
	"net/http"
	"testing"

	"github.com/agentkube/operator/internal/testcluster"
	"github.com/gin-gonic/gin"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func imageRouter(t *testing.T) http.Handler {
	t.Helper()
	gin.SetMode(gin.TestMode)

	web := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "web:1"}, {Name: "proxy", Image: "proxy:2"}}}
	setUp := corev1.PodSpec{
		InitContainers: []corev1.Container{{Name: "prepare", Image: "web:1"}},
		Containers:     []corev1.Container{{Name: "app", Image: "database:3"}},
	}
	named := func(namespace, name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Namespace: namespace, Name: name}
	}
	template := func(spec corev1.PodSpec) corev1.PodTemplateSpec { return corev1.PodTemplateSpec{Spec: spec} }

	cluster := testcluster.New(t,
		&corev1.Pod{ObjectMeta: named("shop", "web-1"), Spec: web, Status: corev1.PodStatus{
			Phase:             corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{Name: "app", ImageID: "sha256:abc"}},
		}},
		&corev1.Pod{ObjectMeta: named("shop", "web-2"), Spec: web},
		&corev1.Pod{ObjectMeta: named("data", "database-0"), Spec: setUp},
		&appsv1.Deployment{ObjectMeta: named("shop", "web"), Spec: appsv1.DeploymentSpec{Template: template(web)},
			Status: appsv1.DeploymentStatus{Replicas: 3, ReadyReplicas: 2}},
		&appsv1.ReplicaSet{ObjectMeta: named("shop", "web-5d9"), Spec: appsv1.ReplicaSetSpec{Template: template(web)}},
		&appsv1.StatefulSet{ObjectMeta: named("data", "database"), Spec: appsv1.StatefulSetSpec{Template: template(setUp)}},
		&appsv1.DaemonSet{ObjectMeta: named("shop", "agent"), Spec: appsv1.DaemonSetSpec{Template: template(web)}},
		&batchv1.Job{ObjectMeta: named("shop", "import"), Spec: batchv1.JobSpec{Template: template(web)}},
		&batchv1.CronJob{ObjectMeta: named("shop", "nightly"), Spec: batchv1.CronJobSpec{
			JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: template(web)}}}},
	)
	handler := NewVulnerabilityHandler(cluster.Store("prod"))

	router := gin.New()
	router.GET("/clusters/:clusterName/images", handler.GetClusterImages)
	router.POST("/clusters/:clusterName/workloads", handler.GetWorkloadsByImage)

	return router
}

func TestEachImageInAClusterIsListedOnce(t *testing.T) {
	router := imageRouter(t)

	for path, want := range map[string]float64{
		"/clusters/prod/images":                3,
		"/clusters/prod/images?namespace=shop": 2,
		"/clusters/prod/images?namespace=none": 0,
	} {
		if got := expectStatus(t, router, "GET", path, "", 200)["count"]; got != want {
			t.Errorf("%s: count = %v, want %v", path, got, want)
		}
	}
	expectStatus(t, router, "GET", "/clusters/missing/images", "", 404)
}

func TestEveryKindOfWorkloadUsingAnImageIsFound(t *testing.T) {
	router := imageRouter(t)

	answer := expectStatus(t, router, "POST", "/clusters/prod/workloads", `{"image": "web:1"}`, 200)
	found := map[string]map[string]any{}
	for _, item := range answer["workloads"].([]any) {
		workload := item.(map[string]any)
		found[workload["kind"].(string)+" "+workload["name"].(string)] = workload
	}

	for _, want := range []string{
		"Pod web-1", "Pod web-2", "Pod database-0", "Deployment web", "ReplicaSet web-5d9",
		"StatefulSet database", "DaemonSet agent", "Job import", "CronJob nightly",
	} {
		if found[want] == nil {
			t.Errorf("%s is missing", want)
		}
	}
	if answer["count"] != 9.0 {
		t.Errorf("count = %v, want 9", answer["count"])
	}
	if got := found["Deployment web"]["status"]; got != "2/3 ready" {
		t.Errorf("status = %v, want 2/3 ready", got)
	}
	containers := found["Pod web-1"]["containers"].([]any)
	if len(containers) != 1 || containers[0].(map[string]any)["imageId"] != "sha256:abc" {
		t.Errorf("containers = %v, want only the one that uses the image", containers)
	}
}

func TestLookingForAnImageNeedsAnImageAndACluster(t *testing.T) {
	router := imageRouter(t)

	expectStatus(t, router, "POST", "/clusters/prod/workloads", `{}`, 400)
	expectStatus(t, router, "POST", "/clusters/missing/workloads", `{"image": "web:1"}`, 404)
	if got := expectStatus(t, router, "POST", "/clusters/prod/workloads", `{"image": "web:2"}`, 200)["count"]; got != 0.0 {
		t.Errorf("count = %v, want none for another version", got)
	}
}
