package search

import (
	"context"
	"net/http"
	"reflect"
	"sort"
	"testing"

	"github.com/agentkube/operator/internal/testcluster"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func object(namespace, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: namespace, Name: name}
}

func withLabels(meta metav1.ObjectMeta, labels map[string]string) metav1.ObjectMeta {
	meta.Labels = labels
	return meta
}

// newSearch returns a controller for a small cluster, and the cluster.
func newSearch(t *testing.T) (*Controller, *testcluster.Cluster) {
	t.Helper()

	cluster := testcluster.New(t,
		&corev1.Namespace{ObjectMeta: object("", "shop")},
		&corev1.Node{ObjectMeta: object("", "worker-1")},
		&corev1.Pod{ObjectMeta: withLabels(object("shop", "web-1"), map[string]string{"app": "web", "tier": "Frontend"})},
		&corev1.Pod{ObjectMeta: withLabels(object("shop", "db-0"), map[string]string{"app": "db"})},
		&corev1.Pod{ObjectMeta: object("shop-test", "web-1")},
		&corev1.Service{ObjectMeta: withLabels(object("shop", "web"), map[string]string{"app": "web"})},
		&appsv1.Deployment{ObjectMeta: object("shop", "web")},
		&appsv1.ReplicaSet{ObjectMeta: object("shop", "web-5d9")},
		&batchv1.Job{ObjectMeta: object("shop", "backup")},
		&batchv1.CronJob{ObjectMeta: object("shop", "backup")},
	)

	cluster.ServeTypes(map[string][]metav1.APIResource{
		"v1": {
			testcluster.Type("namespaces", "Namespace", false),
			testcluster.Type("nodes", "Node", false),
			testcluster.Type("pods", "Pod", true),
			testcluster.Type("services", "Service", true),
			{Name: "pods/log", Kind: "Pod", Namespaced: true, Verbs: []string{"get"}},
			{Name: "endpoints", Kind: "Endpoints", Namespaced: true, Verbs: []string{"create"}},
		},
		"apps/v1": {
			testcluster.Type("deployments", "Deployment", true),
			testcluster.Type("replicasets", "ReplicaSet", true),
		},
		"batch/v1": {
			testcluster.Type("cronjobs", "CronJob", true),
			testcluster.Type("jobs", "Job", true),
		},
	})

	controller, err := NewController(cluster.Config())
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}

	return controller, cluster
}

// find runs a search and returns "type namespace/name" for each result.
func find(t *testing.T, controller *Controller, options SearchOptions) []string {
	t.Helper()

	results, err := controller.Search(context.Background(), options)
	if err != nil {
		t.Fatalf("Search(%+v): %v", options, err)
	}

	found := []string{}
	for _, result := range results {
		found = append(found, result.ResourceType+" "+result.Namespace+"/"+result.ResourceName)
	}
	sort.Strings(found)

	return found
}

func TestSearchFindsWhatTheQueryDescribes(t *testing.T) {
	controller, _ := newSearch(t)

	tests := map[string]struct {
		options SearchOptions
		want    []string
	}{
		"part of a name": {
			SearchOptions{Query: "worker"},
			[]string{"nodes /worker-1"},
		},
		"capitals and spaces do not matter": {
			SearchOptions{Query: "  DB-0  "},
			[]string{"pods shop/db-0"},
		},
		"a label value": {
			SearchOptions{Query: "frontend"},
			[]string{"pods shop/web-1"},
		},
		"every word has to match": {
			SearchOptions{Query: "web shop-test"},
			[]string{"pods shop-test/web-1"},
		},
		"a resource type in the query": {
			SearchOptions{Query: "services web"},
			[]string{"services shop/web"},
		},
		"nothing matches": {
			SearchOptions{Query: "no-such-thing"},
			[]string{},
		},
		"an exact type wins over a longer one": {
			SearchOptions{Query: "backup", ResourceType: "jobs"},
			[]string{"jobs shop/backup"},
		},
		"part of a type": {
			SearchOptions{Query: "backup", ResourceType: "job"},
			[]string{"cronjobs shop/backup", "jobs shop/backup"},
		},
		"a type on its own lists all of them": {
			SearchOptions{ResourceType: "Pods"},
			[]string{"pods shop-test/web-1", "pods shop/db-0", "pods shop/web-1"},
		},
		"one namespace": {
			SearchOptions{Query: "web", ResourceType: "pods", Namespaces: []string{"shop"}},
			[]string{"pods shop/web-1"},
		},
		"two namespaces": {
			SearchOptions{Query: "web", ResourceType: "pods", Namespaces: []string{"shop", "shop-test"}},
			[]string{"pods shop-test/web-1", "pods shop/web-1"},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := find(t, controller, test.options); !reflect.DeepEqual(got, test.want) {
				t.Errorf("found %v, want %v", got, test.want)
			}
		})
	}
}

func TestSearchResultSaysHowToOpenTheResource(t *testing.T) {
	controller, _ := newSearch(t)

	results, err := controller.Search(context.Background(), SearchOptions{Query: "web", ResourceType: "deployments"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	want := []SearchResult{{
		Namespace: "shop", Group: "apps", Version: "v1",
		ResourceType: "deployments", ResourceName: "web", Namespaced: true,
	}}
	if !reflect.DeepEqual(results, want) {
		t.Errorf("results = %+v, want %+v", results, want)
	}

	results, err = controller.Search(context.Background(), SearchOptions{ResourceType: "nodes"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 1 || results[0].Namespaced || results[0].Namespace != "" {
		t.Errorf("results = %+v, want a node that is in no namespace", results)
	}
}

func TestSearchStopsAtTheLimit(t *testing.T) {
	controller, _ := newSearch(t)

	for _, namespaces := range [][]string{nil, {"shop", "shop-test"}} {
		options := SearchOptions{Query: "web", Limit: 2, Namespaces: namespaces}
		if got := find(t, controller, options); len(got) != 2 {
			t.Errorf("namespaces %v: found %v, want 2 results", namespaces, got)
		}
	}
}

func TestOneRefusedResourceDoesNotHideTheOthers(t *testing.T) {
	controller, cluster := newSearch(t)
	cluster.Handle("/api/v1/services", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})

	got := find(t, controller, SearchOptions{Query: "web"})
	want := []string{"deployments shop/web", "pods shop-test/web-1", "pods shop/web-1", "replicasets shop/web-5d9"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("found %v, want %v", got, want)
	}
}

func TestSearchReportsAClusterThatDoesNotAnswer(t *testing.T) {
	cluster := testcluster.New(t)
	for _, path := range []string{"/api", "/apis"} {
		cluster.Handle(path, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		})
	}
	controller, err := NewController(cluster.Config())
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}

	if _, err := controller.Search(context.Background(), SearchOptions{Query: "web"}); err == nil {
		t.Error("the search reported success")
	}
}
