package handlers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentkube/operator/pkg/kubeconfig"
	"github.com/gin-gonic/gin"
	"k8s.io/client-go/tools/clientcmd"
)

const eksName = "arn:aws:eks:eu-west-1:000000000000:cluster/prod"
const eksListedName = "arn:aws:eks:eu-west-1:000000000000:cluster--prod"

// kubeconfigWith returns a file with one context for each name.
func kubeconfigWith(names ...string) string {
	content := "apiVersion: v1\nkind: Config\nclusters:\n- name: c\n  cluster: {server: 'https://cluster.test'}\n" +
		"users:\n- name: u\n  user: {username: someone}\ncontexts:\n"
	for _, name := range names {
		content += "- name: '" + name + "'\n  context: {cluster: c, user: u}\n"
	}

	return content
}

// home makes a temporary home folder with the user's own kubeconfig, and returns its path.
func home(t *testing.T, content string) string {
	t.Helper()

	folder := t.TempDir()
	t.Setenv("HOME", folder)
	t.Setenv("USERPROFILE", folder)
	own := filepath.Join(folder, ".kube", "config")
	if err := os.MkdirAll(filepath.Dir(own), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return own
}

// start loads everything the way the operator does when it starts.
func start(t *testing.T, own string, external ...string) (*gin.Engine, kubeconfig.ContextStore) {
	t.Helper()

	store := kubeconfig.NewContextStore()
	if err := UseSavedContextNames(store, external); err != nil {
		t.Fatal(err)
	}
	if err := kubeconfig.LoadAndStoreKubeConfigs(store, own, kubeconfig.KubeConfig); err != nil {
		t.Fatal(err)
	}
	for _, path := range external {
		if err := kubeconfig.LoadAndStoreKubeConfigs(store, path, kubeconfig.DynamicCluster); err != nil {
			t.Fatal(err)
		}
	}
	if err := LoadUploadedKubeconfigs(store); err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	router.DELETE("/contexts/:name", DeleteContextHandler(store))
	router.PATCH("/contexts/:name", RenameContextHandler(store))

	return router, store
}

func expectListed(t *testing.T, store kubeconfig.ContextStore, want ...string) {
	t.Helper()

	contexts, err := store.GetContexts()
	if err != nil {
		t.Fatal(err)
	}
	if len(contexts) != len(want) {
		t.Errorf("%d contexts are listed, want %v", len(contexts), want)
	}
	for _, name := range want {
		if _, err := store.GetContext(name); err != nil {
			t.Errorf("%s is not listed", name)
		}
	}
}

func expectInFile(t *testing.T, path string, want ...string) {
	t.Helper()

	config, err := clientcmd.LoadFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(config.Contexts) != len(want) {
		t.Errorf("the file has %d contexts, want %v", len(config.Contexts), want)
	}
	for _, name := range want {
		if config.Contexts[name] == nil {
			t.Errorf("%s is not in the file", name)
		}
	}
}

func upload(t *testing.T, store kubeconfig.ContextStore, sourceName string, names ...string) KubeconfigUploadResponse {
	t.Helper()

	response := processKubeconfigContent(kubeconfigWith(names...), sourceName, 0, store)
	if !response.Success {
		t.Fatalf("upload failed: %+v", response)
	}

	return response
}

func TestEKSContextCanBeRenamedAndDeletedInItsFile(t *testing.T) {
	own := home(t, kubeconfigWith(eksName, "dev"))
	router, store := start(t, own)

	expectStatus(t, router, "PATCH", "/contexts/"+eksListedName, `{"name": "prod"}`, 200)
	expectInFile(t, own, "prod", "dev")
	expectListed(t, store, "prod", "dev")

	expectStatus(t, router, "DELETE", "/contexts/prod", `{"allowSystemKubeconfigDeletion": true}`, 200)
	expectInFile(t, own, "dev")
	expectListed(t, store, "dev")
}

func TestAFailedFileChangeLeavesTheListAlone(t *testing.T) {
	own := home(t, kubeconfigWith("prod", "dev"))
	router, store := start(t, own)
	if err := os.WriteFile(own, []byte("contexts: ["), 0o600); err != nil {
		t.Fatal(err)
	}

	expectStatus(t, router, "PATCH", "/contexts/prod", `{"name": "payments"}`, 500)
	expectStatus(t, router, "DELETE", "/contexts/prod", `{"allowSystemKubeconfigDeletion": true}`, 500)
	expectListed(t, store, "prod", "dev")
}

func TestUploadsKeepTheirNamesAfterARestart(t *testing.T) {
	own := home(t, kubeconfigWith("default"))
	_, store := start(t, own)
	upload(t, store, "staging", "default")
	upload(t, store, "my team", "default")
	again := upload(t, store, "staging", "default")
	if got := again.ContextsAdded[0]; got != "staging-default-2" {
		t.Errorf("the second upload is listed as %q, want staging-default-2", got)
	}

	router, store := start(t, own)
	expectListed(t, store, "default", "staging-default", "my_team-default", "staging-default-2")

	expectStatus(t, router, "PATCH", "/contexts/staging-default", `{"name": "eu"}`, 200)
	_, store = start(t, own)
	expectListed(t, store, "default", "eu", "my_team-default", "staging-default-2")
}

func TestDeletingAnUploadRemovesOnlyThatOne(t *testing.T) {
	own := home(t, kubeconfigWith("default"))
	_, store := start(t, own)
	first := upload(t, store, "staging", "default", "extra")
	second := upload(t, store, "client", "default")

	// Older versions also kept every upload in one shared file
	shared, err := sharedUploadsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shared, []byte(kubeconfigWith("default", "old")), 0o600); err != nil {
		t.Fatal(err)
	}

	router, store := start(t, own)
	expectListed(t, store, "default", "staging-default", "staging-extra", "client-default", "old")

	expectStatus(t, router, "DELETE", "/contexts/client-default", "", 200)
	if _, err := os.Stat(filepath.Dir(second.FilePath)); !os.IsNotExist(err) {
		t.Errorf("the folder of the deleted upload is still there: %v", err)
	}
	expectStatus(t, router, "DELETE", "/contexts/staging-default", "", 200)
	expectInFile(t, first.FilePath, "extra")
	expectStatus(t, router, "DELETE", "/contexts/old", "", 200)

	_, store = start(t, own)
	expectListed(t, store, "default", "staging-extra")
	expectInFile(t, own, "default")
}

func TestTheUsersOwnImportedFileIsNotChanged(t *testing.T) {
	own := home(t, kubeconfigWith("dev"))
	external := filepath.Join(t.TempDir(), "work.yaml")
	if err := os.WriteFile(external, []byte(kubeconfigWith("prod", "staging")), 0o600); err != nil {
		t.Fatal(err)
	}
	router, store := start(t, own, external)

	message := expectStatus(t, router, "DELETE", "/contexts/prod", "", 200)["message"].(string)
	if !strings.Contains(message, external) {
		t.Errorf("message = %q, want it to say where the context still is", message)
	}
	expectInFile(t, external, "prod", "staging")
	expectListed(t, store, "dev", "staging")
}

func TestNodeShellChoosesTheClusterForOneCommand(t *testing.T) {
	plain := &kubeconfig.Context{Name: eksListedName, OriginalName: eksName, Path: "/home/me/.kube/config"}
	spaced := &kubeconfig.Context{Name: "my__team's", OriginalName: "my team's", Path: "/home/me/my files/config"}

	for _, test := range []struct {
		cluster    *kubeconfig.Context
		goos, want string
	}{
		{plain, "darwin", "kubectl --context " + eksName + " --kubeconfig /home/me/.kube/config debug node/a"},
		{spaced, "linux", `kubectl --context 'my team'\''s' --kubeconfig '/home/me/my files/config' debug node/a`},
		{spaced, "windows", `kubectl "--context" "my team's" "--kubeconfig" "/home/me/my files/config" debug node/a`},
	} {
		got, err := kubectlCommandFor(test.cluster, "kubectl debug node/a", test.goos)
		if err != nil || got != test.want {
			t.Errorf("%s: got %q, %v, want %q", test.goos, got, err, test.want)
		}
	}

	if _, err := kubectlCommandFor(plain, "ls", "darwin"); err == nil {
		t.Error("a command that is not kubectl was accepted")
	}
}
