package handlers

import (
	"net/http"
	"testing"

	"github.com/agentkube/operator/internal/testcluster"
	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func lookupRouter(t *testing.T) http.Handler {
	t.Helper()
	gin.SetMode(gin.TestMode)

	cluster := testcluster.New(t,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "monitoring"}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring", Name: "grafana"}},
	)
	handler := NewLookupHandler(cluster.Store("prod"))

	router := gin.New()
	router.GET("/tools", handler.GetSupportedTools)
	router.GET("/clusters/:clusterName/tools/:toolName", handler.FindToolInCluster)
	router.POST("/clusters/:clusterName/tools", handler.FindToolsInCluster)

	return router
}

func TestLookingUpOneTool(t *testing.T) {
	router := lookupRouter(t)

	for path, want := range map[string]float64{
		"/clusters/prod/tools/Grafana": 1,
		"/clusters/prod/tools/loki":    0,
		"/clusters/prod/tools/unknown": 0,
	} {
		if got := expectStatus(t, router, "GET", path, "", 200)["count"]; got != want {
			t.Errorf("%s: count = %v, want %v", path, got, want)
		}
	}

	if got := expectStatus(t, router, "GET", "/clusters/missing/tools/grafana", "", 500)["error"]; got == nil {
		t.Error("an unknown cluster gave no message")
	}
}

func TestLookingUpSeveralToolsAtOnce(t *testing.T) {
	router := lookupRouter(t)
	count := func(results any, tool string) any {
		found, _ := results.(map[string]any)[tool].(map[string]any)
		return found["count"]
	}

	results := expectStatus(t, router, "POST", "/clusters/prod/tools", `{"tools": ["grafana", "loki"]}`, 200)["results"]
	if len(results.(map[string]any)) != 2 || count(results, "grafana") != 1.0 || count(results, "loki") != 0.0 {
		t.Errorf("results = %v, want one Grafana and no Loki", results)
	}

	supported := expectStatus(t, router, "GET", "/tools", "", 200)["count"]
	all := expectStatus(t, router, "POST", "/clusters/prod/tools", `{}`, 200)["results"]
	if got := float64(len(all.(map[string]any))); got != supported {
		t.Errorf("an empty list looked up %v tools, want all %v", got, supported)
	}

	expectStatus(t, router, "POST", "/clusters/prod/tools", `{"tools": "grafana"}`, 400)
}
