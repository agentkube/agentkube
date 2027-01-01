package handlers

import (
	"testing"

	"github.com/agentkube/operator/internal/testcluster"
	"github.com/agentkube/operator/pkg/utils"
	"github.com/gin-gonic/gin"
)

// waiting is an operation that does nothing but wait.
type waiting func()

func (w waiting) ProcessOperation(*utils.Operation) error { w(); return nil }
func (w waiting) CanProcess(string) bool                  { return true }

func TestMetricsServerRequestsCanBeFollowed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	queue := utils.NewQueue(utils.QueueConfig{Workers: 1})
	t.Cleanup(queue.Stop)

	// Keep the only worker busy, so that the request below is still waiting
	// when it is looked at.
	started, finish := make(chan struct{}), make(chan struct{})
	queue.RegisterProcessor("wait", waiting(func() { close(started); <-finish }))
	queue.AddOperation("wait", "prod", "test", nil, nil)
	<-started
	t.Cleanup(func() { close(finish) })

	handler := NewMetricsServerHandler(testcluster.New(t).Store("prod"), queue)

	router := gin.New()
	router.GET("/clusters/:clusterName/metrics-server", handler.GetMetricsServerStatus)
	router.DELETE("/clusters/:clusterName/metrics-server", handler.UninstallMetricsServer)
	router.GET("/operations/:operationId", handler.GetOperationStatus)

	status := expectStatus(t, router, "GET", "/clusters/prod/metrics-server", "", 200)["data"].(map[string]any)
	if status["installed"] != false {
		t.Errorf("status = %v, want it not installed", status)
	}
	expectStatus(t, router, "GET", "/clusters/missing/metrics-server", "", 500)

	accepted := expectStatus(t, router, "DELETE", "/clusters/prod/metrics-server", "", 202)
	id, _ := accepted["operationId"].(string)
	operation := expectStatus(t, router, "GET", "/operations/"+id, "", 200)["data"].(map[string]any)
	if operation["target"] != "prod" || operation["status"] != "pending" {
		t.Errorf("operation = %v, want it waiting to run on prod", operation)
	}
	expectStatus(t, router, "GET", "/operations/missing", "", 404)

	// Nothing should be left to run once the cluster has gone.
	queue.CancelOperation(id)
}
