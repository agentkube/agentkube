package kubeconfig

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/agentkube/operator/pkg/cache"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd/api"
)

func expectStored(t *testing.T, store ContextStore, want ...string) {
	t.Helper()

	contexts, err := store.GetContexts()
	if err != nil {
		t.Fatalf("GetContexts: %v", err)
	}

	got := []string{}
	for _, context := range contexts {
		got = append(got, context.Name)
	}
	sort.Strings(got)

	if !reflect.DeepEqual(got, append([]string{}, want...)) {
		t.Errorf("stored contexts = %v, want %v", got, want)
	}
}

func TestStoreAddsFindsAndRemovesContexts(t *testing.T) {
	store := NewContextStore()
	expectStored(t, store)

	for _, name := range []string{"prod", "staging"} {
		if err := store.AddContext(&Context{Name: name}); err != nil {
			t.Fatalf("AddContext(%q): %v", name, err)
		}
	}
	expectStored(t, store, "prod", "staging")

	if err := store.RemoveContext("prod"); err != nil {
		t.Fatalf("RemoveContext: %v", err)
	}
	expectStored(t, store, "staging")

	if _, err := store.GetContext("prod"); !errors.Is(err, cache.ErrNotFound) {
		t.Errorf("GetContext on a removed context = %v, want ErrNotFound", err)
	}
}

func TestContextIsFoundByTheNameItsOwnerGaveIt(t *testing.T) {
	store := NewContextStore()
	context := &Context{
		Name: "arn-prod",
		KubeContext: &api.Context{Extensions: map[string]runtime.Object{
			"agentkube_info": &CustomObject{CustomName: "Production"},
		}},
	}
	if err := store.AddContext(context); err != nil {
		t.Fatalf("AddContext: %v", err)
	}

	got, err := store.GetContext("Production")
	if err != nil {
		t.Fatalf("GetContext: %v", err)
	}
	if got.Name != "arn-prod" {
		t.Errorf("name = %q, want the original context", got.Name)
	}
}

func TestTemporaryContextExpires(t *testing.T) {
	store := NewContextStore()
	if err := store.AddContextWithKeyAndTTL(&Context{Name: "prod"}, "session", 20*time.Millisecond); err != nil {
		t.Fatalf("AddContextWithKeyAndTTL: %v", err)
	}
	if err := store.AddContextWithKeyAndTTL(&Context{Name: "prod"}, "long", time.Hour); err != nil {
		t.Fatalf("AddContextWithKeyAndTTL: %v", err)
	}

	time.Sleep(40 * time.Millisecond)

	if _, err := store.GetContext("session"); !errors.Is(err, cache.ErrNotFound) {
		t.Errorf("GetContext after it expired = %v, want ErrNotFound", err)
	}
	if _, err := store.GetContext("long"); err != nil {
		t.Errorf("GetContext before it expired: %v", err)
	}
}

func TestGoodContextsAreStoredWhenOthersFail(t *testing.T) {
	store := NewContextStore()
	path := writeFile(t, "config", strings.Replace(twoClusters, "user: prod-user\n", "user: nobody\n", 1))

	if err := LoadAndStoreKubeConfigs(store, path, KubeConfig); err == nil {
		t.Error("the context with a missing user was not reported")
	}
	expectStored(t, store, "staging")
}

func TestEditingTheFileUpdatesTheStore(t *testing.T) {
	store := NewContextStore()
	path := writeFile(t, "config", twoClusters)
	if err := LoadAndStoreKubeConfigs(store, path, KubeConfig); err != nil {
		t.Fatalf("LoadAndStoreKubeConfigs: %v", err)
	}
	if err := store.AddContext(&Context{Name: "uploaded", Source: DynamicCluster}); err != nil {
		t.Fatalf("AddContext: %v", err)
	}
	expectStored(t, store, "prod", "staging", "uploaded")

	edited := strings.Replace(oneCluster("staging"), "staging.example.test", "moved.example.test", 1) + `- name: dev
  context:
    cluster: staging-cluster
    user: staging-user
`
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syncContexts(store, path, KubeConfig); err != nil {
		t.Fatalf("syncContexts: %v", err)
	}

	expectStored(t, store, "dev", "staging", "uploaded")
	staging, err := store.GetContext("staging")
	if err != nil {
		t.Fatalf("GetContext: %v", err)
	}
	if staging.Cluster.Server != "https://moved.example.test" {
		t.Errorf("server = %q, want the edited address", staging.Cluster.Server)
	}
}

func TestUnreadableFileDoesNotEmptyTheStore(t *testing.T) {
	store := NewContextStore()
	path := writeFile(t, "config", twoClusters)
	if err := LoadAndStoreKubeConfigs(store, path, KubeConfig); err != nil {
		t.Fatalf("LoadAndStoreKubeConfigs: %v", err)
	}

	if err := os.WriteFile(path, []byte("contexts: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syncContexts(store, path, KubeConfig); err == nil {
		t.Error("a half-written file was read without an error")
	}
	expectStored(t, store, "prod", "staging")

	if err := syncContexts(store, filepath.Join(t.TempDir(), "missing"), KubeConfig); err == nil {
		t.Error("a missing file was read without an error")
	}
	expectStored(t, store, "prod", "staging")
}
