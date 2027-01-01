package metrics

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/agentkube/operator/internal/testcluster"
	"github.com/agentkube/operator/pkg/utils"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	serviceAccounts = schema.GroupVersionResource{Version: "v1", Resource: "serviceaccounts"}
	services        = schema.GroupVersionResource{Version: "v1", Resource: "services"}
	deployments     = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	clusterRoles    = schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}
	clusterBindings = schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"}
	roleBindings    = schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"}
	apiServices     = schema.GroupVersionResource{Group: "apiregistration.k8s.io", Version: "v1", Resource: "apiservices"}
)

func metricsDeployment(ready int32) *appsv1.Deployment {
	replicas := int32(2)
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "metrics-server"},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{
				{Name: "metrics-server", Image: "registry.k8s.io/metrics-server/metrics-server:v0.7.2"},
			}}},
		},
		Status: appsv1.DeploymentStatus{Replicas: replicas, ReadyReplicas: ready, AvailableReplicas: ready},
	}
}

func metricsService() *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "metrics-server"},
		Spec:       corev1.ServiceSpec{ClusterIP: "10.0.0.7", Ports: []corev1.ServicePort{{Port: 443}}},
	}
}

func newManager(t *testing.T, cluster *testcluster.Cluster) *MetricsServerManager {
	t.Helper()

	queue := utils.NewQueue(utils.QueueConfig{Workers: 1})
	t.Cleanup(queue.Stop)

	return NewMetricsServerManager(cluster.Store("prod"), queue)
}

func TestStatusOfAMetricsServerThatIsNotInstalled(t *testing.T) {
	status, err := newManager(t, testcluster.New(t)).GetStatus("prod")
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if status.Installed || status.Ready {
		t.Errorf("status = %+v, want it not installed", status)
	}
}

func TestStatusOfAnInstalledMetricsServer(t *testing.T) {
	for ready, want := range map[int32]bool{0: false, 1: false, 2: true} {
		cluster := testcluster.New(t, metricsDeployment(ready), metricsService())

		status, err := newManager(t, cluster).GetStatus("prod")
		if err != nil {
			t.Fatalf("GetStatus: %v", err)
		}
		if !status.Installed || status.Ready != want {
			t.Errorf("%d of 2 ready: installed = %v, ready = %v; want ready = %v", ready, status.Installed, status.Ready, want)
		}
		if status.Version != "v0.7.2" || status.ServiceAddress != "metrics-server.kube-system.svc.cluster.local:443" {
			t.Errorf("version = %q, address = %q", status.Version, status.ServiceAddress)
		}
	}
}

func TestStatusNamesTheMissingParts(t *testing.T) {
	status, err := newManager(t, testcluster.New(t, metricsDeployment(2))).GetStatus("prod")
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}

	missing := []string{}
	for _, component := range status.Components {
		if component.Status == "NotFound" {
			missing = append(missing, component.Name)
		}
	}
	want := []string{"service", "serviceaccount", "clusterrole", "clusterrolebinding"}
	if !reflect.DeepEqual(missing, want) {
		t.Errorf("missing parts = %v, want %v", missing, want)
	}
}

func TestStatusReportsAClusterItCannotReach(t *testing.T) {
	cluster := testcluster.New(t)
	cluster.Handle("/apis/apps/v1/namespaces/kube-system/deployments/metrics-server",
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	manager := newManager(t, cluster)

	for _, name := range []string{"prod", "missing"} {
		if status, err := manager.GetStatus(name); err == nil || status.Error == "" {
			t.Errorf("%s: status = %+v, %v; want an error", name, status, err)
		}
	}
}

func TestInstallAddsEveryPartAndUninstallTakesThemAway(t *testing.T) {
	// The deployment is there and ready from the start, which also shows that
	// installing twice is not an error. Without it, Install waits for minutes.
	cluster := testcluster.New(t, metricsDeployment(2),
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "dns"}})
	processor := NewMetricsProcessor(newManager(t, cluster))

	if err := processor.ProcessOperation(&utils.Operation{Type: "metrics-install", Target: "prod"}); err != nil {
		t.Fatalf("install: %v", err)
	}
	expectParts(t, cluster, map[schema.GroupVersionResource][]string{
		serviceAccounts: {"kube-system/metrics-server"},
		services:        {"kube-system/dns", "kube-system/metrics-server"},
		deployments:     {"kube-system/metrics-server"},
		roleBindings:    {"kube-system/metrics-server-auth-reader"},
		clusterRoles:    {"/system:aggregated-metrics-reader", "/system:metrics-server"},
		clusterBindings: {"/metrics-server:system:auth-delegator", "/system:metrics-server"},
		apiServices:     {"/v1beta1.metrics.k8s.io"},
	})

	if err := processor.ProcessOperation(&utils.Operation{Type: "metrics-uninstall", Target: "prod"}); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	expectParts(t, cluster, map[schema.GroupVersionResource][]string{
		serviceAccounts: {},
		services:        {"kube-system/dns"},
		deployments:     {},
		roleBindings:    {},
		clusterRoles:    {},
		clusterBindings: {},
		apiServices:     {},
	})
}

func expectParts(t *testing.T, cluster *testcluster.Cluster, want map[schema.GroupVersionResource][]string) {
	t.Helper()

	for resource, names := range want {
		if got := cluster.Names(resource); !reflect.DeepEqual(got, names) {
			t.Errorf("%s = %v, want %v", resource.Resource, got, names)
		}
	}
}

func TestInstallStopsAtThePartThatIsRefused(t *testing.T) {
	cluster := testcluster.New(t, metricsDeployment(2))
	cluster.Handle("/api/v1/namespaces/kube-system/services",
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	processor := NewMetricsProcessor(newManager(t, cluster))

	if err := processor.ProcessOperation(&utils.Operation{Type: "metrics-install", Target: "prod"}); err == nil {
		t.Error("the installation reported success")
	}
	if err := processor.ProcessOperation(&utils.Operation{Type: "metrics-install", Target: "missing"}); err == nil {
		t.Error("an unknown cluster reported success")
	}
	if err := processor.ProcessOperation(&utils.Operation{Type: "other", Target: "prod"}); err == nil {
		t.Error("an unknown operation reported success")
	}
}
