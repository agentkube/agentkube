package trivy

import (
	"context"
	"net/http"
	"testing"

	"github.com/agentkube/operator/internal/testcluster"
)

const reportsPath = "/apis/aquasecurity.github.io/v1alpha1/"

func report(name, kind string, content map[string]any) map[string]any {
	return map[string]any{
		"apiVersion": "aquasecurity.github.io/v1alpha1",
		"kind":       kind,
		"metadata": map[string]any{
			"name": name, "namespace": "shop", "creationTimestamp": "2026-01-02T03:04:05Z",
			"ownerReferences": []any{map[string]any{"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": "web-5d9", "uid": "1"}},
		},
		"report": content,
	}
}

func listOf(kind string, items ...any) map[string]any {
	return map[string]any{"apiVersion": "aquasecurity.github.io/v1alpha1", "kind": kind + "List", "items": items}
}

func TestVulnerabilitiesAreCountedBySeverity(t *testing.T) {
	found := []any{}
	for _, severity := range []string{"CRITICAL", "HIGH", "HIGH", "MEDIUM", "LOW", "LOW", "LOW", "UNKNOWN"} {
		found = append(found, map[string]any{"severity": severity})
	}
	cluster := testcluster.New(t)
	cluster.Serve(reportsPath+"namespaces/shop/vulnerabilityreports", listOf("VulnerabilityReport",
		report("web", "VulnerabilityReport", map[string]any{"vulnerabilities": found}),
		report("clean", "VulnerabilityReport", map[string]any{}),
	))
	controller := &Controller{restConfig: cluster.Config()}

	reports, err := controller.GetVulnerabilityReports(context.Background(), "shop")
	if err != nil {
		t.Fatalf("GetVulnerabilityReports: %v", err)
	}
	if len(reports) != 2 {
		t.Fatalf("reports = %+v, want 2", reports)
	}
	if want := (VulnerabilitySummary{Critical: 1, High: 2, Medium: 1, Low: 3, Unknown: 1}); reports[0].Summary != want {
		t.Errorf("summary = %+v, want %+v", reports[0].Summary, want)
	}
	if owner := reports[0].Owner; owner == nil || owner.Kind != "ReplicaSet" || owner.Name != "web-5d9" {
		t.Errorf("owner = %+v, want the replica set", owner)
	}
	if reports[1].Summary != (VulnerabilitySummary{}) {
		t.Errorf("summary = %+v, want nothing found", reports[1].Summary)
	}
}

func TestReportsThatAreNotSetUpAreAnEmptyList(t *testing.T) {
	controller := &Controller{restConfig: testcluster.New(t).Config()}

	audits, err := controller.GetConfigAuditReports(context.Background(), "")
	if err != nil || audits == nil || len(audits) != 0 {
		t.Errorf("audits = %v, %v; want an empty list", audits, err)
	}
	compliance, err := controller.GetClusterComplianceReports(context.Background())
	if err != nil || compliance == nil || len(compliance) != 0 {
		t.Errorf("compliance = %v, %v; want an empty list", compliance, err)
	}
}

func TestReportsThatCannotBeReadAreAnError(t *testing.T) {
	cluster := testcluster.New(t)
	for _, kind := range []string{"vulnerabilityreports", "configauditreports", "clustercompliancereports"} {
		cluster.Handle(reportsPath+kind, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	}
	controller := &Controller{restConfig: cluster.Config()}

	if _, err := controller.GetVulnerabilityReports(context.Background(), ""); err == nil {
		t.Error("vulnerability reports gave no error")
	}
	if _, err := controller.GetConfigAuditReports(context.Background(), ""); err == nil {
		t.Error("audit reports gave no error")
	}
	if _, err := controller.GetClusterComplianceReports(context.Background()); err == nil {
		t.Error("compliance reports gave no error")
	}
}
