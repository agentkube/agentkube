package metrics

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/agentkube/operator/internal/testcluster"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const usagePath = "/apis/metrics.k8s.io/v1beta1/namespaces/shop/pods/web"

// usage is what the Metrics Server answers for a pod: CPU and memory in use
// for each container.
func usage(containers map[string][2]string) map[string]any {
	list := []any{}
	for name, used := range containers {
		list = append(list, map[string]any{
			"name":  name,
			"usage": map[string]any{"cpu": used[0], "memory": used[1]},
		})
	}

	return map[string]any{
		"apiVersion": "metrics.k8s.io/v1beta1",
		"kind":       "PodMetrics",
		"metadata":   map[string]any{"namespace": "shop", "name": "web"},
		"timestamp":  "2026-01-02T03:04:05Z",
		"containers": list,
	}
}

func resources(cpu, memory string) corev1.ResourceList {
	return corev1.ResourceList{
		corev1.ResourceCPU:    resource.MustParse(cpu),
		corev1.ResourceMemory: resource.MustParse(memory),
	}
}

// webPod has two containers that each ask for half a CPU and 256 MiB.
func webPod() *corev1.Pod {
	container := func(name string) corev1.Container {
		return corev1.Container{Name: name, Resources: corev1.ResourceRequirements{
			Requests: resources("500m", "256Mi"),
			Limits:   resources("1", "512Mi"),
		}}
	}

	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{container("app"), container("proxy")}},
	}
}

func newMetrics(t *testing.T, cluster *testcluster.Cluster, options *MetricsOptions) *MetricsController {
	t.Helper()

	controller, err := NewMetricsController(cluster.Config(), options)
	if err != nil {
		t.Fatalf("NewMetricsController: %v", err)
	}

	return controller
}

func mustGetMetrics(t *testing.T, controller *MetricsController) *PodMetrics {
	t.Helper()

	metrics, err := controller.GetPodMetrics(context.Background(), "shop", "web")
	if err != nil {
		t.Fatalf("GetPodMetrics: %v", err)
	}

	return metrics
}

func refuse(cluster *testcluster.Cluster) {
	cluster.Handle(usagePath, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
}

func TestPodUsageIsComparedWithWhatItAskedFor(t *testing.T) {
	cluster := testcluster.New(t, webPod())
	cluster.Serve(usagePath, usage(map[string][2]string{
		"app":   {"250m", "64Mi"},
		"proxy": {"50m", "192Mi"},
	}))

	metrics := mustGetMetrics(t, newMetrics(t, cluster, nil))

	if metrics.PodName != "web" || metrics.Namespace != "shop" || metrics.Source != "metrics-server" {
		t.Errorf("metrics are for %s/%s from %q", metrics.Namespace, metrics.PodName, metrics.Source)
	}
	if cpu := metrics.CPU; cpu.CurrentUsageCore != 0.3 || cpu.RequestedCPU != "1" || cpu.LimitCPU != "2" || cpu.UsagePercentage != 30 {
		t.Errorf("pod CPU = %+v, want 0.3 of 1 core, or 30%%", cpu)
	}
	if memory := metrics.Memory; memory.CurrentUsageMiB != 256 || memory.RequestedMemoryMiB != 512 ||
		memory.LimitMemoryMiB != 1024 || memory.UsagePercentage != 50 {
		t.Errorf("pod memory = %+v, want 256 of 512 MiB, or 50%%", memory)
	}

	for _, container := range metrics.Containers {
		want := map[string][2]float64{"app": {50, 25}, "proxy": {10, 75}}[container.Name]
		if container.CPU.UsagePercentage != want[0] || container.Memory.UsagePercentage != want[1] {
			t.Errorf("%s = %v%% CPU and %v%% memory, want %v", container.Name,
				container.CPU.UsagePercentage, container.Memory.UsagePercentage, want)
		}
	}
	if len(metrics.History) != 1 || metrics.History[0].CPU != 0.3 || metrics.History[0].Memory != 256 {
		t.Errorf("history = %+v, want the first reading", metrics.History)
	}
	if _, err := json.Marshal(metrics); err != nil {
		t.Errorf("the metrics cannot be sent to the app: %v", err)
	}
}

func TestContainerWithNoReadingYetIsStillListed(t *testing.T) {
	cluster := testcluster.New(t, webPod())
	cluster.Serve(usagePath, usage(map[string][2]string{"app": {"250m", "64Mi"}}))

	metrics := mustGetMetrics(t, newMetrics(t, cluster, nil))

	if len(metrics.Containers) != 2 {
		t.Fatalf("containers = %+v, want both", metrics.Containers)
	}
	proxy := metrics.Containers[1]
	if proxy.Name != "proxy" || proxy.CPU.CurrentUsageCore != 0 || proxy.Memory.RequestedMemoryMiB != 256 {
		t.Errorf("container = %+v, want what it asked for and no usage", proxy)
	}
}

func TestUsageIsShownWhenThePodCannotBeRead(t *testing.T) {
	cluster := testcluster.New(t)
	cluster.Serve(usagePath, usage(map[string][2]string{"app": {"250m", "64Mi"}}))

	metrics := mustGetMetrics(t, newMetrics(t, cluster, nil))

	if metrics.CPU.CurrentUsageCore != 0.25 || metrics.CPU.RequestedCPU != "" {
		t.Errorf("CPU = %+v, want the usage alone", metrics.CPU)
	}
}

func TestRecentMetricsAreReused(t *testing.T) {
	cluster := testcluster.New(t, webPod())
	cluster.Serve(usagePath, usage(map[string][2]string{"app": {"250m", "64Mi"}}))
	controller := newMetrics(t, cluster, nil)
	mustGetMetrics(t, controller)

	refuse(cluster)

	if metrics := mustGetMetrics(t, controller); metrics.CPU.CurrentUsageCore != 0.25 || metrics.RefreshError != "" {
		t.Errorf("metrics = %+v, want the reading from a moment ago", metrics)
	}
}

func TestLastKnownMetricsAreShownWithTheReasonTheyAreOld(t *testing.T) {
	cluster := testcluster.New(t, webPod())
	cluster.Serve(usagePath, usage(map[string][2]string{"app": {"250m", "64Mi"}}))
	controller := newMetrics(t, cluster, &MetricsOptions{MaxHistoryPoints: 5})
	mustGetMetrics(t, controller)

	refuse(cluster)

	if metrics := mustGetMetrics(t, controller); metrics.CPU.CurrentUsageCore != 0.25 || metrics.RefreshError == "" {
		t.Errorf("metrics = %+v, want the old reading and an error", metrics)
	}
}

func TestPodWithNoMetricsAtAllIsAnError(t *testing.T) {
	controller := newMetrics(t, testcluster.New(t, webPod()), nil)

	if metrics, err := controller.GetPodMetrics(context.Background(), "shop", "web"); err == nil {
		t.Errorf("metrics = %+v, want an error", metrics)
	}
}

func TestHistoryKeepsTheNewestReadings(t *testing.T) {
	cluster := testcluster.New(t, webPod())
	controller := newMetrics(t, cluster, &MetricsOptions{MaxHistoryPoints: 3})

	var metrics *PodMetrics
	for _, cpu := range []string{"100m", "200m", "300m", "400m", "500m"} {
		cluster.Serve(usagePath, usage(map[string][2]string{"app": {cpu, "64Mi"}}))
		metrics = mustGetMetrics(t, controller)
	}

	got := []float64{}
	for _, point := range metrics.History {
		got = append(got, point.CPU)
	}
	if len(got) != 3 || got[0] != 0.3 || got[1] != 0.4 || got[2] != 0.5 {
		t.Errorf("history = %v, want the last three readings in order", got)
	}
}

func TestCleanupForgetsPodsNobodyHasLookedAtForAWhile(t *testing.T) {
	controller := newMetrics(t, testcluster.New(t), &MetricsOptions{MetricsValidDuration: 60})
	controller.metrics["shop/old"] = &PodMetrics{LastUpdated: time.Now().Add(-3 * time.Minute)}
	controller.metrics["shop/new"] = &PodMetrics{LastUpdated: time.Now().Add(-time.Minute)}

	controller.CleanupCache()

	if _, found := controller.metrics["shop/old"]; found {
		t.Error("an old reading was kept")
	}
	if _, found := controller.metrics["shop/new"]; !found {
		t.Error("a recent reading was dropped")
	}
}
