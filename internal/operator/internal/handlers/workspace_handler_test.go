package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentkube/operator/pkg/workspace"
	"github.com/gin-gonic/gin"
)

// send runs one request through a router and returns the status and body.
func send(t *testing.T, router http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()

	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)

	var decoded map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("%s %s: the response is not a JSON object: %q", method, path, response.Body.String())
	}

	return response.Code, decoded
}

func expectStatus(t *testing.T, router http.Handler, method, path, body string, want int) map[string]any {
	t.Helper()

	status, decoded := send(t, router, method, path, body)
	if status != want {
		t.Fatalf("%s %s = %d %v, want %d", method, path, status, decoded, want)
	}

	return decoded
}

func workspaceRouter(t *testing.T) http.Handler {
	t.Helper()
	t.Setenv("CONFIG", t.TempDir())
	gin.SetMode(gin.TestMode)

	if err := workspace.NewWorkspaceManager().InitializeFile(); err != nil {
		t.Fatalf("InitializeFile: %v", err)
	}

	handler := NewWorkspaceHandler()
	router := gin.New()
	router.GET("/workspaces", handler.ListWorkspaces)
	router.POST("/workspaces", handler.CreateWorkspace)
	router.GET("/workspaces/:name", handler.GetWorkspace)
	router.PATCH("/workspaces/:name", handler.UpdateWorkspace)
	router.DELETE("/workspaces/:name", handler.DeleteWorkspace)
	router.POST("/workspaces/:name/clusters", handler.AddClusterToWorkspace)
	router.DELETE("/workspaces/:name/clusters/:clusterName", handler.RemoveClusterFromWorkspace)

	return router
}

const prodCluster = `{"name": "prod", "context": "prod-admin", "server": "https://prod.example.test"}`

func TestWorkspaceLifecycleOverHTTP(t *testing.T) {
	router := workspaceRouter(t)

	if got := expectStatus(t, router, "GET", "/workspaces", "", 200)["workspaces"]; len(got.([]any)) != 0 {
		t.Errorf("workspaces on first run = %v, want an empty list", got)
	}

	expectStatus(t, router, "POST", "/workspaces", `{"name": "payments", "description": "Billing"}`, 201)
	expectStatus(t, router, "POST", "/workspaces", `{"name": "payments"}`, 409)
	expectStatus(t, router, "POST", "/workspaces/payments/clusters", prodCluster, 200)
	expectStatus(t, router, "POST", "/workspaces/payments/clusters", prodCluster, 409)

	got := expectStatus(t, router, "GET", "/workspaces/payments", "", 200)
	clusters := got["clusters"].([]any)
	if len(clusters) != 1 || clusters[0].(map[string]any)["context"] != "prod-admin" {
		t.Errorf("clusters = %v, want the one that was added", clusters)
	}

	expectStatus(t, router, "DELETE", "/workspaces/payments/clusters/prod", "", 200)
	expectStatus(t, router, "DELETE", "/workspaces/payments/clusters/prod", "", 404)
	expectStatus(t, router, "DELETE", "/workspaces/payments", "", 200)
	expectStatus(t, router, "DELETE", "/workspaces/payments", "", 404)
	expectStatus(t, router, "GET", "/workspaces/payments", "", 404)
}

func TestRenamingAWorkspaceKeepsWhatWasNotSent(t *testing.T) {
	router := workspaceRouter(t)
	expectStatus(t, router, "POST", "/workspaces",
		`{"name": "payments", "description": "Billing", "clusters": [`+prodCluster+`]}`, 201)

	expectStatus(t, router, "PATCH", "/workspaces/payments", `{"name": "billing"}`, 200)

	got := expectStatus(t, router, "GET", "/workspaces/billing", "", 200)
	if got["description"] != "Billing" || len(got["clusters"].([]any)) != 1 {
		t.Errorf("after the rename = %v, want the description and cluster kept", got)
	}
	expectStatus(t, router, "GET", "/workspaces/payments", "", 404)
}

func TestAllClustersCanBeTakenOutOfAWorkspaceAtOnce(t *testing.T) {
	router := workspaceRouter(t)
	expectStatus(t, router, "POST", "/workspaces", `{"name": "payments", "clusters": [`+prodCluster+`]}`, 201)

	expectStatus(t, router, "PATCH", "/workspaces/payments", `{"clusters": []}`, 200)

	if got := expectStatus(t, router, "GET", "/workspaces/payments", "", 200)["clusters"]; len(got.([]any)) != 0 {
		t.Errorf("clusters = %v, want none", got)
	}
}

func TestWorkspaceRequestsThatCannotBeCarriedOut(t *testing.T) {
	router := workspaceRouter(t)
	expectStatus(t, router, "POST", "/workspaces", `{"name": "payments"}`, 201)
	expectStatus(t, router, "POST", "/workspaces", `{"name": "search"}`, 201)

	expectStatus(t, router, "POST", "/workspaces", `{"description": "no name"}`, 400)
	expectStatus(t, router, "POST", "/workspaces", `{"name": `, 400)
	expectStatus(t, router, "PATCH", "/workspaces/payments", `not json`, 400)
	expectStatus(t, router, "PATCH", "/workspaces/payments", `{"name": "search"}`, 409)
	expectStatus(t, router, "PATCH", "/workspaces/missing", `{"name": "billing"}`, 404)
	expectStatus(t, router, "POST", "/workspaces/payments/clusters", `{"name": "prod"}`, 400)

	if got := expectStatus(t, router, "GET", "/workspaces", "", 200)["workspaces"]; len(got.([]any)) != 2 {
		t.Errorf("workspaces = %v, want both left as they were", got)
	}
}
