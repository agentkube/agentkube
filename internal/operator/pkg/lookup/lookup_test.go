package lookup

import (
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/agentkube/operator/internal/testcluster"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func namespace(name string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

func service(namespace, name string, labels map[string]string, ports ...corev1.ServicePort) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: labels},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, Ports: ports},
	}
}

func lookupIn(cluster *testcluster.Cluster) *ToolLookup {
	return NewToolLookup(cluster.Store("prod"))
}

func mustFind(t *testing.T, lookup *ToolLookup, tool string) []ToolInstance {
	t.Helper()

	instances, err := lookup.FindToolInCluster("prod", tool)
	if err != nil {
		t.Fatalf("FindToolInCluster(%q): %v", tool, err)
	}

	return instances
}

func addresses(instances []ToolInstance) []string {
	result := []string{}
	for _, instance := range instances {
		result = append(result, instance.ServiceAddress)
	}

	return result
}

func TestToolIsFoundByNameOrLabelInAnyNamespace(t *testing.T) {
	cluster := testcluster.New(t,
		namespace("default"), namespace("monitoring"), namespace("team"),
		service("default", "web", map[string]string{"app": "web"}),
		service("monitoring", "my-grafana", nil),
		service("team", "dashboards", map[string]string{"app.kubernetes.io/name": "grafana"}),
	)
	want := []string{
		"my-grafana.monitoring.svc.cluster.local",
		"dashboards.team.svc.cluster.local",
	}

	for _, tool := range []string{"grafana", "Grafana"} {
		if got := addresses(mustFind(t, lookupIn(cluster), tool)); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: found %v, want %v", tool, got, want)
		}
	}
	if got := mustFind(t, lookupIn(cluster), "loki"); len(got) != 0 {
		t.Errorf("loki: found %v, want none", got)
	}
}

func TestPortsAreResolvedToTheOnesTheContainerUses(t *testing.T) {
	grafana := service("monitoring", "grafana", nil,
		corev1.ServicePort{Name: "service", Port: 80, TargetPort: intstr.FromString("dashboard"), Protocol: "TCP"},
		corev1.ServicePort{Name: "metrics", Port: 9100, TargetPort: intstr.FromInt32(9101), Protocol: "TCP", NodePort: 30100},
	)
	grafana.Spec.Selector = map[string]string{"app": "grafana"}

	pod := func(name string, ports ...corev1.ContainerPort) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring", Name: name, Labels: map[string]string{"app": name}},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: name, Ports: ports}}},
		}
	}
	cluster := testcluster.New(t, namespace("monitoring"), grafana,
		pod("grafana",
			corev1.ContainerPort{Name: "dashboard", ContainerPort: 3000},
			corev1.ContainerPort{Name: "metrics", ContainerPort: 9101}),
		pod("other", corev1.ContainerPort{Name: "dashboard", ContainerPort: 9999}),
	)

	instances := mustFind(t, lookupIn(cluster), "grafana")
	if len(instances) != 1 {
		t.Fatalf("found %v, want one", instances)
	}
	want := ToolInstance{
		ServiceAddress: "grafana.monitoring.svc.cluster.local",
		Namespace:      "monitoring",
		ServiceType:    "ClusterIP",
		ServiceURL:     "http://grafana.monitoring.svc.cluster.local:80",
		Ports: []ServicePort{
			{Name: "service", Port: 80, TargetPort: 3000, ContainerPort: 3000, Protocol: "TCP"},
			{Name: "metrics", Port: 9100, TargetPort: 9101, ContainerPort: 9101, Protocol: "TCP", NodePort: 30100},
		},
	}
	if !reflect.DeepEqual(instances[0], want) {
		t.Errorf("found %+v, want %+v", instances[0], want)
	}
}

func TestWebAddressUsesTheWebPort(t *testing.T) {
	tests := map[string]struct {
		ports []corev1.ServicePort
		want  string
	}{
		"named http":   {[]corev1.ServicePort{{Name: "grpc", Port: 9095}, {Name: "http-web", Port: 9090}}, "http://loki.logs.svc.cluster.local:9090"},
		"usual number": {[]corev1.ServicePort{{Name: "grpc", Port: 9095}, {Name: "ui", Port: 3000}}, "http://loki.logs.svc.cluster.local:3000"},
		"only one":     {[]corev1.ServicePort{{Port: 3100}}, "http://loki.logs.svc.cluster.local:3100"},
		"no ports":     {nil, "loki.logs.svc.cluster.local"},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			cluster := testcluster.New(t, namespace("logs"), service("logs", "loki", nil, test.ports...))

			instances := mustFind(t, lookupIn(cluster), "loki")
			if len(instances) != 1 || instances[0].ServiceURL != test.want {
				t.Errorf("found %+v, want the address %q", instances, test.want)
			}
		})
	}
}

func TestLookupAnswersForToolsAndClustersItDoesNotKnow(t *testing.T) {
	lookup := lookupIn(testcluster.New(t))

	if instances, err := lookup.FindToolInCluster("prod", "no-such-tool"); err != nil || len(instances) != 0 {
		t.Errorf("unknown tool = %v, %v; want nothing and no error", instances, err)
	}
	if _, err := lookup.FindToolInCluster("missing", "grafana"); err == nil {
		t.Error("an unknown cluster gave no error")
	}
}

func TestOneNamespaceThatIsRefusedDoesNotHideTheOthers(t *testing.T) {
	cluster := testcluster.New(t,
		namespace("locked"), namespace("open"),
		service("open", "grafana", nil),
	)
	cluster.Handle("/api/v1/namespaces/locked/services", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})

	want := []string{"grafana.open.svc.cluster.local"}
	if got := addresses(mustFind(t, lookupIn(cluster), "grafana")); !reflect.DeepEqual(got, want) {
		t.Errorf("found %v, want %v", got, want)
	}
}

func TestEverySupportedToolCanBeLookedUp(t *testing.T) {
	lookup := lookupIn(testcluster.New(t, namespace("default")))

	tools := lookup.GetSupportedTools()
	if !slices.Contains(tools, "prometheus") || !slices.Contains(tools, "grafana") {
		t.Errorf("supported tools = %v", tools)
	}
	for _, tool := range tools {
		mustFind(t, lookup, tool)
	}
}
