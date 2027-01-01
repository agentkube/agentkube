package vul

import (
	"reflect"
	"testing"
)

func TestTheSameFindingIsCountedOnce(t *testing.T) {
	found := &table{Rows: []row{
		newRow("openssl", "3.0.1", "3.0.2", "deb", "CVE-1", "Critical"),
		newRow("openssl", "3.0.1", "3.0.2", "deb", "CVE-1", "Critical"),
		newRow("openssl", "3.0.1", "3.0.2", "deb", "CVE-2", "High"),
		newRow("libssl", "3.0.1", "3.0.2", "deb", "CVE-1", "Critical"),
		newRow("zlib", "1.2", naValue, "deb", "CVE-3", "Medium"),
		newRow("bash", "5.1", wontFix, "deb", "CVE-4", "Low"),
		newRow("curl", "8.0", "", "deb", "CVE-5", "Negligible"),
	}}

	found.dedup()

	want := tally{Critical: 2, High: 1, Medium: 1, Low: 1, Unknown: 1, Total: 6}
	if got := newTally(found); !reflect.DeepEqual(got, want) {
		t.Errorf("totals = %+v, want %+v", got, want)
	}
}

func TestExcludedWorkloadsAreNotScanned(t *testing.T) {
	settings := ImageScans{Exclusions: Exclusions{
		Namespaces: []string{"kube-system"},
		Labels:     map[string][]string{"scan": {"no", "never"}},
	}}

	tests := map[string]struct {
		namespace string
		labels    map[string]string
		want      bool
	}{
		"an ordinary workload":         {"shop", map[string]string{"app": "web"}, false},
		"an excluded namespace":        {"kube-system", nil, true},
		"a similar namespace":          {"kube-system-2", nil, false},
		"an excluded label":            {"shop", map[string]string{"scan": "never"}, true},
		"the label with another value": {"shop", map[string]string{"scan": "yes"}, false},
	}
	for name, test := range tests {
		if got := settings.ShouldExclude(test.namespace, test.labels); got != test.want {
			t.Errorf("%s: excluded = %v, want %v", name, got, test.want)
		}
	}
}
