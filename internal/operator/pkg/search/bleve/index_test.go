package bleve

import (
	"context"
	"reflect"
	"sort"
	"testing"

	"github.com/agentkube/operator/internal/testcluster"
	"github.com/agentkube/operator/pkg/search"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
)

// newController keeps its indexes in a folder that goes away with the test.
func newController(t *testing.T) *Controller {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)

	return openController(t)
}

// openController starts on whatever a previous one saved, as a restart does.
func openController(t *testing.T) *Controller {
	t.Helper()

	controller, err := NewController()
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	t.Cleanup(func() { closeIndex(t, controller, "prod") })

	return controller
}

// closeIndex matters on Windows, where an open file cannot be removed.
func closeIndex(t *testing.T, controller *Controller, cluster string) {
	t.Helper()

	if err := controller.CloseClusterIndex(cluster); err != nil {
		t.Errorf("CloseClusterIndex: %v", err)
	}
}

func shopCluster(t *testing.T) *testcluster.Cluster {
	t.Helper()

	meta := func(namespace, name string, labels map[string]string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: labels}
	}
	cluster := testcluster.New(t,
		&corev1.Namespace{ObjectMeta: meta("", "shop", nil)},
		&corev1.Namespace{ObjectMeta: meta("", "blog", nil)},
		&corev1.Node{ObjectMeta: meta("", "worker", nil)},
		&corev1.Pod{ObjectMeta: meta("shop", "web", map[string]string{"tier": "frontend"})},
		&corev1.Pod{ObjectMeta: meta("blog", "web", nil)},
		&appsv1.Deployment{ObjectMeta: meta("shop", "web", nil)},
	)
	cluster.ServeTypes(map[string][]metav1.APIResource{
		"v1": {
			testcluster.Type("nodes", "Node", false),
			testcluster.Type("pods", "Pod", true),
		},
		"apps/v1": {testcluster.Type("deployments", "Deployment", true)},
	})

	return cluster
}

// indexShop reads the whole sample cluster into the "prod" index.
func indexShop(t *testing.T, controller *Controller, options IndexOptions) (*Searcher, *IndexStats) {
	t.Helper()

	config := shopCluster(t).Config()
	index, err := controller.GetOrCreateClusterIndex("prod", config)
	if err != nil {
		t.Fatalf("GetOrCreateClusterIndex: %v", err)
	}
	indexer, err := NewIndexer(index, config)
	if err != nil {
		t.Fatalf("NewIndexer: %v", err)
	}
	stats, err := indexer.IndexAllResources(context.Background(), options)
	if err != nil {
		t.Fatalf("IndexAllResources: %v", err)
	}

	return NewSearcher(index), stats
}

func find(t *testing.T, searcher *Searcher, options search.SearchOptions, fuzzy bool) []string {
	t.Helper()

	results, _, err := searcher.Search(context.Background(), options, fuzzy)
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

func TestIndexedResourcesCanBeFound(t *testing.T) {
	searcher, _ := indexShop(t, newController(t), IndexOptions{})

	tests := map[string]struct {
		options search.SearchOptions
		fuzzy   bool
		want    []string
	}{
		"by name":         {search.SearchOptions{Query: "web"}, false, []string{"deployments shop/web", "pods blog/web", "pods shop/web"}},
		"capitals":        {search.SearchOptions{Query: "WORKER"}, false, []string{"nodes /worker"}},
		"by label":        {search.SearchOptions{Query: "frontend"}, false, []string{"pods shop/web"}},
		"every word":      {search.SearchOptions{Query: "web blog"}, false, []string{"pods blog/web"}},
		"by type":         {search.SearchOptions{Query: "web", ResourceType: "pods"}, false, []string{"pods blog/web", "pods shop/web"}},
		"by namespace":    {search.SearchOptions{ResourceType: "pods", Namespaces: []string{"shop"}}, false, []string{"pods shop/web"}},
		"two namespaces":  {search.SearchOptions{ResourceType: "pods", Namespaces: []string{"shop", "blog"}}, false, []string{"pods blog/web", "pods shop/web"}},
		"misspelt":        {search.SearchOptions{Query: "worcer"}, false, []string{}},
		"misspelt, fuzzy": {search.SearchOptions{Query: "worcer"}, true, []string{"nodes /worker"}},
		"nothing":         {search.SearchOptions{Query: "missing"}, false, []string{}},
		"everything":      {search.SearchOptions{}, false, []string{"deployments shop/web", "nodes /worker", "pods blog/web", "pods shop/web"}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := find(t, searcher, test.options, test.fuzzy); !reflect.DeepEqual(got, test.want) {
				t.Errorf("found %v, want %v", got, test.want)
			}
		})
	}

	if got := find(t, searcher, search.SearchOptions{Query: "web", Limit: 2}, false); len(got) != 2 {
		t.Errorf("found %v, want 2 results", got)
	}
}

func TestIndexingCanBeNarrowed(t *testing.T) {
	searcher, stats := indexShop(t, newController(t), IndexOptions{
		ResourceTypes: []string{"Pods"},
		Namespaces:    []string{"shop"},
	})

	if want := []string{"pods shop/web"}; !reflect.DeepEqual(find(t, searcher, search.SearchOptions{}, false), want) {
		t.Errorf("indexed %v, want %v", find(t, searcher, search.SearchOptions{}, false), want)
	}
	if stats.DocumentCount != 1 || stats.ResourceCounts["pods"] != 1 {
		t.Errorf("stats = %+v, want one pod", stats)
	}
}

func TestStatusFollowsAnIndexThroughItsLife(t *testing.T) {
	controller := newController(t)
	expectStatus := func(controller *Controller, want string) *IndexStatus {
		t.Helper()
		status, err := controller.GetIndexStatus("prod")
		if err != nil {
			t.Fatalf("GetIndexStatus: %v", err)
		}
		if status.Status != want {
			t.Fatalf("status = %+v, want %q", status, want)
		}
		return status
	}

	expectStatus(controller, "not_indexed")

	_, stats := indexShop(t, controller, IndexOptions{})
	if got := expectStatus(controller, "healthy").Stats.DocumentCount; got != stats.DocumentCount || got != 4 {
		t.Errorf("documents = %d, want 4", got)
	}

	controller.SetOperation("prod", &OperationInfo{Type: "rebuild", Status: "in_progress"})
	expectStatus(controller, "indexing")
	controller.ClearOperation("prod")
	expectStatus(controller, "healthy")

	err := controller.UpdateMetadata("prod", func(m *ClusterIndexMetadata) { m.LastIndexed = stats.LastIndexed })
	if err != nil {
		t.Fatalf("UpdateMetadata: %v", err)
	}
	closeIndex(t, controller, "prod")

	restarted := openController(t)
	status := expectStatus(restarted, "healthy")
	if status.Stats.DocumentCount != 4 || !status.Stats.LastIndexed.Equal(stats.LastIndexed) {
		t.Errorf("after a restart = %+v, want the saved index", status.Stats)
	}
	if clusters, err := restarted.ListIndexedClusters(); err != nil || len(clusters) != 1 {
		t.Errorf("ListIndexedClusters = %v, %v; want one", clusters, err)
	}

	if err := restarted.DeleteClusterIndex("prod"); err != nil {
		t.Fatalf("DeleteClusterIndex: %v", err)
	}
	expectStatus(restarted, "not_indexed")
	if clusters, err := restarted.ListIndexedClusters(); err != nil || len(clusters) != 0 {
		t.Errorf("ListIndexedClusters = %v, %v; want none", clusters, err)
	}
	expectStatus(openController(t), "not_indexed")
}

func TestClusterChangesReachTheIndex(t *testing.T) {
	controller := newController(t)
	searcher, _ := indexShop(t, controller, IndexOptions{})
	watcher := NewResourceWatcher(searcher.index, nil, nil, nil)

	pods := search.APIResource{Version: "v1", Resource: "pods", Kind: "Pod", Namespaced: true}
	change := func(kind watch.EventType, name string, labels map[string]string) WatchEvent {
		pod := &unstructured.Unstructured{}
		pod.SetNamespace("shop")
		pod.SetName(name)
		pod.SetLabels(labels)
		return WatchEvent{Type: string(kind), Resource: mapResourceToWatchEvent(pod, pods, kind)}
	}

	watcher.executeBatch([]WatchEvent{
		change(watch.Added, "cache", nil),
		change(watch.Modified, "web", map[string]string{"tier": "backend"}),
	})
	for query, want := range map[string][]string{
		"cache":    {"pods shop/cache"},
		"backend":  {"pods shop/web"},
		"frontend": {},
	} {
		if got := find(t, searcher, search.SearchOptions{Query: query}, false); !reflect.DeepEqual(got, want) {
			t.Errorf("%q found %v, want %v", query, got, want)
		}
	}

	watcher.executeBatch([]WatchEvent{change(watch.Deleted, "cache", nil)})
	if got := find(t, searcher, search.SearchOptions{Query: "cache"}, false); len(got) != 0 {
		t.Errorf("a deleted pod was still found: %v", got)
	}
	if got := watcher.GetEventsProcessed(); got != 3 {
		t.Errorf("events processed = %d, want 3", got)
	}
}
