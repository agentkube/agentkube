package canvas

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/agentkube/operator/internal/testcluster"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
)

func named(namespace, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: namespace, Name: name, UID: types.UID(name + "-id")}
}

func ownedBy(meta metav1.ObjectMeta, apiVersion, kind, owner string) metav1.ObjectMeta {
	meta.OwnerReferences = []metav1.OwnerReference{
		{APIVersion: apiVersion, Kind: kind, Name: owner, UID: types.UID(owner + "-id")},
	}
	return meta
}

func labelled(meta metav1.ObjectMeta, app string) metav1.ObjectMeta {
	meta.Labels = map[string]string{"app": app}
	return meta
}

// shop is a web app with what usually surrounds one, next to another app that
// must not appear in its graph.
func shop() []runtime.Object {
	podSpec := corev1.PodSpec{
		ServiceAccountName: "web",
		NodeName:           "worker-1",
		Containers: []corev1.Container{{
			Name:    "app",
			EnvFrom: []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "settings"}}}},
		}},
		Volumes: []corev1.Volume{
			{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "uploads"}}},
			{Name: "pages", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "pages"}}}},
		},
	}
	selects := func(app string) corev1.ServiceSpec {
		return corev1.ServiceSpec{Selector: map[string]string{"app": app}}
	}
	ingress := &networkingv1.Ingress{ObjectMeta: named("shop", "public")}
	ingress.Spec.Rules = []networkingv1.IngressRule{{IngressRuleValue: networkingv1.IngressRuleValue{
		HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{{
			Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: "web"}},
		}}},
	}}}

	return []runtime.Object{
		&corev1.Node{ObjectMeta: named("", "worker-1")},
		&corev1.Node{ObjectMeta: named("", "worker-2")},
		&appsv1.Deployment{ObjectMeta: named("shop", "web"), Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: podSpec}}},
		&appsv1.ReplicaSet{ObjectMeta: ownedBy(named("shop", "web-5d9"), "apps/v1", "Deployment", "web")},
		&corev1.Pod{ObjectMeta: labelled(ownedBy(named("shop", "web-5d9-x1"), "apps/v1", "ReplicaSet", "web-5d9"), "web"), Spec: podSpec},
		&corev1.Pod{ObjectMeta: labelled(named("shop", "db-0"), "db")},
		&corev1.ConfigMap{ObjectMeta: named("shop", "settings")},
		&corev1.ConfigMap{ObjectMeta: named("shop", "pages")},
		&corev1.ConfigMap{ObjectMeta: named("shop", "unused")},
		&corev1.PersistentVolumeClaim{ObjectMeta: named("shop", "uploads"), Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "disk-1"}},
		&corev1.PersistentVolume{ObjectMeta: named("", "disk-1")},
		&corev1.Service{ObjectMeta: named("shop", "web"), Spec: selects("web")},
		&corev1.Service{ObjectMeta: named("shop", "db"), Spec: selects("db")},
		ingress,
		&corev1.ServiceAccount{ObjectMeta: named("shop", "web")},
		&rbacv1.RoleBinding{
			ObjectMeta: named("shop", "web-reads"),
			Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: "web"}},
			RoleRef:    rbacv1.RoleRef{Kind: "Role", Name: "reader"},
		},
		&rbacv1.Role{ObjectMeta: named("shop", "reader")},
		&autoscalingv2.HorizontalPodAutoscaler{
			ObjectMeta: named("shop", "web-scale"),
			Spec:       autoscalingv2.HorizontalPodAutoscalerSpec{ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{Kind: "Deployment", Name: "web"}},
		},
	}
}

func graphOf(t *testing.T, objects []runtime.Object, group, resourceType, name string) *DependencyGraphResponse {
	t.Helper()

	controller, err := NewController(testcluster.New(t, objects...).Config())
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	graph, err := controller.GetDeepDependencyGraph(context.Background(), ResourceIdentifier{
		Namespace: "shop", Group: group, Version: "v1", ResourceType: resourceType, ResourceName: name,
	})
	if err != nil {
		t.Fatalf("GetDeepDependencyGraph: %v", err)
	}

	return graph
}

// edges describes each connection as "type/name relation type/name".
func edges(t *testing.T, graph *DependencyGraphResponse) []string {
	t.Helper()

	nodes := map[string]string{}
	for _, node := range graph.Nodes {
		nodes[node.ID] = node.Data["resourceType"].(string) + "/" + node.Data["resourceName"].(string)
	}
	result := []string{}
	for _, edge := range graph.Edges {
		if nodes[edge.Source] == "" || nodes[edge.Target] == "" {
			t.Errorf("edge %+v ends at something that is not in the graph", edge)
		}
		result = append(result, nodes[edge.Source]+" "+edge.Relationship+" "+nodes[edge.Target])
	}
	sort.Strings(result)

	return result
}

func TestPodGraphShowsEverythingThePodRestsOn(t *testing.T) {
	graph := graphOf(t, shop(), "", "pods", "web-5d9-x1")

	want := []string{
		"persistentvolumeclaims/uploads bound-to persistentvolumes/disk-1",
		"pods/web-5d9-x1 claims persistentvolumeclaims/uploads",
		"pods/web-5d9-x1 env-from configmaps/settings",
		"pods/web-5d9-x1 mounts configmaps/pages",
		"pods/web-5d9-x1 owned-by replicasets/web-5d9",
		"pods/web-5d9-x1 scheduled-on nodes/worker-1",
		"pods/web-5d9-x1 selected-by services/web",
		"pods/web-5d9-x1 uses-account serviceaccounts/web",
		"replicasets/web-5d9 owned-by deployments/web",
		"rolebindings/web-reads grants roles/reader",
		"serviceaccounts/web bound-by rolebindings/web-reads",
		"services/web routes-to ingresses/public",
	}
	if got := edges(t, graph); !reflect.DeepEqual(got, want) {
		t.Errorf("edges:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if graph.Stats.TotalNodes != len(graph.Nodes) || graph.Stats.TotalNodes != len(want)+1 {
		t.Errorf("stats = %+v, want %d nodes", graph.Stats, len(want)+1)
	}
	if got := graph.Stats.CategoryCounts; got["workloads"] != 3 || got["storage"] != 2 || got["compute"] != 1 {
		t.Errorf("categories = %v", got)
	}
}

func TestDeploymentGraphReachesItsPodsAndAutoscaler(t *testing.T) {
	graph := graphOf(t, shop(), "apps", "deployments", "web")

	got := strings.Join(edges(t, graph), "\n")
	for _, want := range []string{
		"deployments/web manages replicasets/web-5d9",
		"replicasets/web-5d9 manages pods/web-5d9-x1",
		"deployments/web scales horizontalpodautoscalers/web-scale",
		"deployments/web mounts configmaps/pages",
		"pods/web-5d9-x1 scheduled-on nodes/worker-1",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing from:\n%s", want, got)
		}
	}
	for _, unrelated := range []string{"db", "unused", "worker-2"} {
		if strings.Contains(got, unrelated) {
			t.Errorf("%q should not be in the graph:\n%s", unrelated, got)
		}
	}

	seen := map[string]bool{}
	for _, node := range graph.Nodes {
		if seen[node.ID] {
			t.Errorf("%s is drawn twice", node.ID)
		}
		seen[node.ID] = true
	}
}

func TestGraphIsStillDrawnWhenSomethingIsMissing(t *testing.T) {
	kept := []runtime.Object{}
	for _, object := range shop() {
		if _, isNode := object.(*corev1.Node); !isNode {
			kept = append(kept, object)
		}
	}

	got := strings.Join(edges(t, graphOf(t, kept, "", "pods", "web-5d9-x1")), "\n")
	if strings.Contains(got, "nodes/") || !strings.Contains(got, "mounts configmaps/pages") {
		t.Errorf("edges:\n%s\nwant everything but the missing node", got)
	}
}

func TestGraphOfAWorkloadThatIsNotThereIsAnError(t *testing.T) {
	controller, err := NewController(testcluster.New(t, shop()...).Config())
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	_, err = controller.GetDeepDependencyGraph(context.Background(), ResourceIdentifier{
		Namespace: "shop", Version: "v1", ResourceType: "pods", ResourceName: "gone",
	})
	if err == nil {
		t.Error("a graph was drawn for a pod that does not exist")
	}
}

func TestSimpleGraphFollowsADeploymentToItsPods(t *testing.T) {
	controller, err := NewController(testcluster.New(t, shop()...).Config())
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	graph, err := controller.GetGraphNodes(context.Background(), ResourceIdentifier{
		Namespace: "shop", Group: "apps", Version: "v1", ResourceType: "deployments", ResourceName: "web",
	}, false)
	if err != nil {
		t.Fatalf("GetGraphNodes: %v", err)
	}

	if len(graph.Nodes) != 3 || len(graph.Edges) != 2 {
		t.Fatalf("graph has %d nodes and %d edges, want 3 and 2", len(graph.Nodes), len(graph.Edges))
	}
	for i, edge := range graph.Edges {
		if edge.Source != graph.Nodes[i].ID || edge.Target != graph.Nodes[i+1].ID {
			t.Errorf("edge %d = %+v, want deployment to replica set to pod", i, edge)
		}
	}
}
