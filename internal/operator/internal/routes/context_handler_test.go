package routes

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentkube/operator/internal/testcluster"
	"github.com/agentkube/operator/pkg/cache"
	"github.com/agentkube/operator/pkg/config"
	"github.com/agentkube/operator/pkg/kubeconfig"
)

func get(t *testing.T, store kubeconfig.ContextStore, method, path, body string) (int, string) {
	t.Helper()

	router := SetupRouter(config.Config{}, store, cache.New[interface{}]())
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)

	return response.Code, response.Body.String()
}

// The app uses the listed name in addresses, and the other two with kubectl.
func TestContextIsDescribedWithItsRealNameAndFile(t *testing.T) {
	context := testcluster.New(t).Context("cluster--prod")
	context.OriginalName = "cluster/prod"
	context.Path = "/home/me/work.yaml"
	store := kubeconfig.NewContextStore()
	if err := store.AddContext(context); err != nil {
		t.Fatal(err)
	}

	status, body := get(t, store, "GET", "/api/v1/contexts/cluster--prod", "")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	var got SimplifiedContext
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}

	origin := got.MetaData["origin"].(map[string]any)
	if got.Name != "cluster--prod" || got.MetaData["originalName"] != "cluster/prod" || origin["kubeconfig"] != "/home/me/work.yaml" {
		t.Errorf("name = %q, details = %v", got.Name, got.MetaData)
	}
}

func TestKubectlIsRefusedForAnUnknownCluster(t *testing.T) {
	status, body := get(t, kubeconfig.NewContextStore(), "POST", "/api/v1/cluster/nowhere/kubectl", `{"command": ["kubectl", "version"]}`)
	if status != 400 || !strings.Contains(body, "nowhere") {
		t.Errorf("status = %d, body = %s, want 400 and the name", status, body)
	}
}
