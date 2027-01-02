package kubeconfig

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const eksName = "arn:aws:eks:eu-west-1:000000000000:cluster/prod"

// writeFileAs writes a kubeconfig with a name that matters to the test.
func writeFileAs(t *testing.T, path, content string) string {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func loadInto(t *testing.T, store ContextStore, path string, source int) {
	t.Helper()

	if err := LoadAndStoreKubeConfigs(store, path, source); err != nil {
		t.Fatalf("LoadAndStoreKubeConfigs(%s): %v", path, err)
	}
}

// expectServer checks which cluster a name opens.
func expectServer(t *testing.T, store ContextStore, name, server string) {
	t.Helper()

	context, err := store.GetContext(name)
	if err != nil {
		t.Errorf("GetContext(%q): %v", name, err)
		return
	}
	if context.Cluster.Server != server {
		t.Errorf("%q opens %s, want %s", name, context.Cluster.Server, server)
	}
}

// adminAt returns a file whose only context is called admin.
func adminAt(server string) string {
	return strings.Replace(oneCluster("admin"), "https://admin.example.test", server, 1)
}

func TestContextKeepsItsRealNameAndFile(t *testing.T) {
	path := writeFile(t, "config", strings.Replace(oneCluster("prod"), "contexts:\n- name: prod\n", "contexts:\n- name: "+eksName+"\n", 1))
	store := NewContextStore()
	loadInto(t, store, path, KubeConfig)

	context, err := store.GetContext("arn:aws:eks:eu-west-1:000000000000:cluster--prod")
	if err != nil {
		t.Fatalf("GetContext: %v", err)
	}
	got := strings.Join(context.KubectlArgs(), " ")
	if want := "--context " + eksName + " --kubeconfig " + path; got != want {
		t.Errorf("kubectl options = %q, want %q", got, want)
	}
}

func TestContextsThatShareANameAreAllListed(t *testing.T) {
	folder := t.TempDir()
	store := NewContextStore()
	loadInto(t, store, writeFileAs(t, filepath.Join(folder, ".kube", "config"), adminAt("https://own.test")), KubeConfig)
	loadInto(t, store, writeFileAs(t, filepath.Join(folder, "work.yaml"), adminAt("https://work.test")), DynamicCluster)
	loadInto(t, store, writeFileAs(t, filepath.Join(folder, "client", "config"), adminAt("https://client.test")), DynamicCluster)
	loadInto(t, store, writeFileAs(t, filepath.Join(folder, "other", "work.yaml"), adminAt("https://other.test")), DynamicCluster)

	expectStored(t, store, "admin", "admin@client", "admin@work", "admin@work-2")
	expectServer(t, store, "admin", "https://own.test")
	expectServer(t, store, "admin@work", "https://work.test")
	expectServer(t, store, "admin@client", "https://client.test")
	expectServer(t, store, "admin@work-2", "https://other.test")
}

func TestContextsInOneFileThatLookAlikeAreAllListed(t *testing.T) {
	content := strings.NewReplacer("contexts:\n- name: prod\n", "contexts:\n- name: team/prod\n",
		"- name: staging\n  context", "- name: team--prod\n  context").Replace(twoClusters)
	store := NewContextStore()
	loadInto(t, store, writeFileAs(t, filepath.Join(t.TempDir(), "work.yaml"), content), DynamicCluster)

	expectStored(t, store, "team--prod", "team--prod@work")
	expectServer(t, store, "team--prod", "https://prod.example.test:6443")
	expectServer(t, store, "team--prod@work", "https://staging.example.test")
}

// kubectl uses the first file that has a context, so the app must too.
func TestFirstFileInKubeconfigWins(t *testing.T) {
	paths := strings.Join([]string{
		writeFile(t, "first", adminAt("https://first.test")),
		writeFile(t, "second", adminAt("https://second.test")),
	}, string(os.PathListSeparator))
	store := NewContextStore()
	loadInto(t, store, paths, KubeConfig)
	if err := syncContexts(store, paths, KubeConfig); err != nil {
		t.Fatal(err)
	}

	expectStored(t, store, "admin")
	expectServer(t, store, "admin", "https://first.test")
}

func TestChangingOneImportedFileLeavesTheOthersAlone(t *testing.T) {
	store := NewContextStore()
	work := writeFile(t, "work.yaml", oneCluster("work"))
	loadInto(t, store, work, DynamicCluster)
	loadInto(t, store, writeFile(t, "client.yaml", oneCluster("client")), DynamicCluster)
	loadInto(t, store, writeFile(t, "config", adminAt("https://upload.test")), DynamicCluster)

	writeFileAs(t, work, oneCluster("moved"))
	if err := syncContexts(store, work, DynamicCluster); err != nil {
		t.Fatalf("syncContexts: %v", err)
	}

	expectStored(t, store, "admin", "client", "moved")
}

func TestReloadingAFileKeepsTheNameItsContextHas(t *testing.T) {
	folder := t.TempDir()
	own := writeFileAs(t, filepath.Join(folder, ".kube", "config"), adminAt("https://own.test"))
	work := writeFileAs(t, filepath.Join(folder, "work.yaml"), adminAt("https://work.test"))
	store := NewContextStore()
	loadInto(t, store, own, KubeConfig)
	loadInto(t, store, work, DynamicCluster)

	// The name "admin" becomes free, but the open cluster must not change its name
	if err := store.RemoveContext("admin"); err != nil {
		t.Fatal(err)
	}
	if err := syncContexts(store, work, DynamicCluster); err != nil {
		t.Fatal(err)
	}

	expectStored(t, store, "admin@work")
}

// restart returns a new store that reads the names an earlier one saved.
func restart(t *testing.T, file string, paths ...string) ContextStore {
	t.Helper()

	store := NewContextStore()
	if err := store.UseSavedNames(file, paths); err != nil {
		t.Fatalf("UseSavedNames: %v", err)
	}

	return store
}

func TestANameOpensTheSameClusterAfterARestart(t *testing.T) {
	folder := t.TempDir()
	names := filepath.Join(folder, "names.json")
	own := filepath.Join(folder, ".kube", "config")
	work := writeFileAs(t, filepath.Join(folder, "work.yaml"), adminAt("https://work.test"))

	store := restart(t, names, work)
	loadInto(t, store, work, DynamicCluster)
	expectServer(t, store, "admin", "https://work.test")

	// The user's own file gets a context with the same name while the app is closed
	writeFileAs(t, own, adminAt("https://own.test"))
	store = restart(t, names, work)
	loadInto(t, store, own, KubeConfig)
	loadInto(t, store, work, DynamicCluster)
	expectServer(t, store, "admin", "https://work.test")
	expectServer(t, store, "admin@kube", "https://own.test")

	// Once the imported file is no longer used, its name is free again
	store = restart(t, names)
	loadInto(t, store, own, KubeConfig)
	expectStored(t, store, "admin")
	expectServer(t, store, "admin", "https://own.test")
}

func TestRenamingAnImportedContextLasts(t *testing.T) {
	folder := t.TempDir()
	names := filepath.Join(folder, "names.json")
	work := writeFileAs(t, filepath.Join(folder, "work.yaml"), twoClusters)
	store := restart(t, names, work)
	loadInto(t, store, work, DynamicCluster)

	if err := store.RenameContext("prod", "payments"); err != nil {
		t.Fatalf("RenameContext: %v", err)
	}
	if err := store.RenameContext("payments", "staging"); !errors.Is(err, ErrNameTaken) {
		t.Errorf("renaming to a name in use = %v, want ErrNameTaken", err)
	}
	if err := syncContexts(store, work, DynamicCluster); err != nil {
		t.Fatal(err)
	}
	expectStored(t, store, "payments", "staging")

	store = restart(t, names, work)
	loadInto(t, store, work, DynamicCluster)
	expectStored(t, store, "payments", "staging")
	expectServer(t, store, "payments", "https://prod.example.test:6443")
}

func TestDamagedNamesFileDoesNotStopLoading(t *testing.T) {
	folder := t.TempDir()
	names := writeFileAs(t, filepath.Join(folder, "names.json"), "[{")
	work := writeFileAs(t, filepath.Join(folder, "work.yaml"), oneCluster("work"))

	store := NewContextStore()
	if err := store.UseSavedNames(names, []string{work}); err == nil {
		t.Error("a damaged file was read without an error")
	}
	loadInto(t, store, work, DynamicCluster)
	expectStored(t, store, "work")
}
