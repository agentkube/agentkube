package kubeconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/clientcmd/api"
)

// sharedCluster has two contexts for one cluster, which is how people switch
// between namespaces or accounts.
const sharedCluster = `
apiVersion: v1
kind: Config
current-context: admin
clusters:
- name: prod-cluster
  cluster:
    server: https://prod.example.test
users:
- name: admin-user
  user:
    username: admin
- name: viewer-user
  user:
    username: viewer
contexts:
- name: admin
  context:
    cluster: prod-cluster
    user: admin-user
- name: viewer
  context:
    cluster: prod-cluster
    user: viewer-user
`

func readConfig(t *testing.T, path string) *api.Config {
	t.Helper()

	config, err := clientcmd.LoadFromFile(path)
	if err != nil {
		t.Fatalf("the saved file cannot be read: %v", err)
	}

	return config
}

func expectKeys[T any](t *testing.T, what string, values map[string]T, want ...string) {
	t.Helper()

	got := []string{}
	for key := range values {
		got = append(got, key)
	}
	sort.Strings(got)

	if !reflect.DeepEqual(got, append([]string{}, want...)) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func parse(t *testing.T, content string) api.Config {
	t.Helper()

	config, err := clientcmd.Load([]byte(content))
	if err != nil {
		t.Fatal(err)
	}

	return *config
}

func TestWriteToFileAddsToWhatIsAlreadyThere(t *testing.T) {
	folder := t.TempDir()
	if err := WriteToFile(parse(t, oneCluster("prod")), folder); err != nil {
		t.Fatalf("WriteToFile: %v", err)
	}
	if err := WriteToFile(parse(t, oneCluster("dev")), folder); err != nil {
		t.Fatalf("WriteToFile: %v", err)
	}

	config := readConfig(t, filepath.Join(folder, "config"))
	expectKeys(t, "contexts", config.Contexts, "dev", "prod")
	expectKeys(t, "clusters", config.Clusters, "dev-cluster", "prod-cluster")
	expectKeys(t, "users", config.AuthInfos, "dev-user", "prod-user")

	files, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Errorf("files left behind: %v, want only config", files)
	}
}

func TestWriteToFileDoesNotReplaceAContextWithTheSameName(t *testing.T) {
	folder := t.TempDir()
	if err := WriteToFile(parse(t, oneCluster("prod")), folder); err != nil {
		t.Fatalf("WriteToFile: %v", err)
	}

	other := parse(t, oneCluster("prod"))
	other.Clusters["prod-cluster"].Server = "https://other.example.test"
	if err := WriteToFile(other, folder); err != nil {
		t.Fatalf("WriteToFile: %v", err)
	}

	config := readConfig(t, filepath.Join(folder, "config"))
	if got := config.Clusters["prod-cluster"].Server; got != "https://prod.example.test" {
		t.Errorf("server = %q, want the saved one kept", got)
	}
}

func TestRemovingAContextKeepsWhatOthersStillUse(t *testing.T) {
	path := writeFile(t, "config", sharedCluster)

	if err := RemoveContextFromFile("viewer", path); err != nil {
		t.Fatalf("RemoveContextFromFile: %v", err)
	}
	config := readConfig(t, path)
	expectKeys(t, "contexts", config.Contexts, "admin")
	expectKeys(t, "clusters", config.Clusters, "prod-cluster")
	expectKeys(t, "users", config.AuthInfos, "admin-user")

	if err := RemoveContextFromFile("admin", path); err != nil {
		t.Fatalf("RemoveContextFromFile: %v", err)
	}
	config = readConfig(t, path)
	expectKeys(t, "contexts", config.Contexts)
	expectKeys(t, "clusters", config.Clusters)
	expectKeys(t, "users", config.AuthInfos)
}

func TestRemovingAContextKeepsASharedUser(t *testing.T) {
	config := parse(t, sharedCluster)
	config.Contexts["viewer"].AuthInfo = "admin-user"
	path := filepath.Join(t.TempDir(), "config")
	if err := clientcmd.WriteToFile(config, path); err != nil {
		t.Fatal(err)
	}

	if err := RemoveContextFromFile("viewer", path); err != nil {
		t.Fatalf("RemoveContextFromFile: %v", err)
	}
	expectKeys(t, "users", readConfig(t, path).AuthInfos, "admin-user", "viewer-user")
}

func TestRenamingAContextKeepsItSelectedAndConnected(t *testing.T) {
	path := writeFile(t, "config", sharedCluster)

	if err := RenameContextInFile("admin", "production", path); err != nil {
		t.Fatalf("RenameContextInFile: %v", err)
	}

	config := readConfig(t, path)
	expectKeys(t, "contexts", config.Contexts, "production", "viewer")
	if config.CurrentContext != "production" {
		t.Errorf("current context = %q, want it to follow the rename", config.CurrentContext)
	}
	if got := config.Contexts["production"]; got.Cluster != "prod-cluster" || got.AuthInfo != "admin-user" {
		t.Errorf("renamed context = %+v, want the same cluster and user", got)
	}

	if err := RenameContextInFile("viewer", "read-only", path); err != nil {
		t.Fatalf("RenameContextInFile: %v", err)
	}
	if got := readConfig(t, path).CurrentContext; got != "production" {
		t.Errorf("current context = %q after renaming another one", got)
	}
}

func TestRefusedChangesLeaveTheFileAlone(t *testing.T) {
	path := writeFile(t, "config", sharedCluster)

	if err := RenameContextInFile("admin", "viewer", path); err == nil {
		t.Error("a rename onto a name in use was accepted")
	}
	if err := RenameContextInFile("missing", "production", path); err == nil {
		t.Error("a context that is not there was renamed")
	}
	if err := RemoveContextFromFile("missing", path); err == nil {
		t.Error("a context that is not there was removed")
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != sharedCluster {
		t.Errorf("the file was changed to:\n%s", got)
	}

	missing := filepath.Join(t.TempDir(), "missing")
	if err := RenameContextInFile("admin", "production", missing); err == nil {
		t.Error("a rename in a missing file was accepted")
	}
	if err := RemoveContextFromFile("admin", missing); err == nil {
		t.Error("a removal from a missing file was accepted")
	}
}
