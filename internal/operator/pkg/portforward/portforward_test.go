package portforward

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentkube/operator/internal/testcluster"
	"github.com/agentkube/operator/pkg/cache"
)

func stored(forwards ...portForward) cache.Cache[interface{}] {
	store := cache.New[interface{}]()
	for _, forward := range forwards {
		portforwardStore(store, forward)
	}
	return store
}

func forward(cluster, id string) portForward {
	return portForward{
		ID: id, Cluster: cluster, Namespace: "shop", Pod: "web-1", Port: "8080", TargetPort: "80",
		Status: RUNNING, closeChan: make(chan struct{}, 1),
	}
}

func list(t *testing.T, store cache.Cache[interface{}], cluster string) []portForward {
	t.Helper()

	response := httptest.NewRecorder()
	GetPortForwards(store, response, httptest.NewRequest(http.MethodGet, "/?cluster="+cluster, nil))
	var forwards []portForward
	if err := json.Unmarshal(response.Body.Bytes(), &forwards); err != nil || response.Code != http.StatusOK {
		t.Fatalf("status %d, %s", response.Code, response.Body)
	}

	return forwards
}

func stop(store cache.Cache[interface{}], body string) int {
	response := httptest.NewRecorder()
	StopOrDeletePortForward(store, response, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	return response.Code
}

func TestForwardsAreListedForTheirCluster(t *testing.T) {
	store := stored(forward("prod", "a"), forward("prod", "b"), forward("staging", "c"))

	if got := list(t, store, "prod"); len(got) != 2 || got[0].Cluster != "prod" || got[1].Cluster != "prod" {
		t.Errorf("forwards = %+v, want the two in prod", got)
	}
	if got := list(t, store, "staging"); len(got) != 1 || got[0].ID != "c" || got[0].Port != "8080" || got[0].Status != RUNNING {
		t.Errorf("forwards = %+v, want the one in staging", got)
	}
	if got := list(t, store, "dev"); got == nil || len(got) != 0 {
		t.Errorf("forwards = %+v, want an empty list", got)
	}
}

func TestStoppedForwardIsClosedAndStaysInTheList(t *testing.T) {
	running := forward("prod", "a")
	store := stored(running)

	if code := stop(store, `{"cluster":"prod","id":"a","stopOrDelete":true}`); code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}

	select {
	case <-running.closeChan:
	default:
		t.Error("the connection was not told to close")
	}
	if got := list(t, store, "prod"); len(got) != 1 || got[0].Status != STOPPED {
		t.Errorf("forwards = %+v, want it shown as stopped", got)
	}
}

func TestDeletedForwardLeavesTheList(t *testing.T) {
	store := stored(forward("prod", "a"), forward("prod", "b"))

	if code := stop(store, `{"cluster":"prod","id":"a","stopOrDelete":false}`); code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if got := list(t, store, "prod"); len(got) != 1 || got[0].ID != "b" {
		t.Errorf("forwards = %+v, want only b", got)
	}
}

func TestStoppingNeedsAForwardThatExists(t *testing.T) {
	store := stored(forward("prod", "a"))

	for body, want := range map[string]int{
		`{"cluster":"prod"}`:             http.StatusBadRequest,
		`{"id":"a"}`:                     http.StatusBadRequest,
		`not json`:                       http.StatusBadRequest,
		`{"cluster":"staging","id":"a"}`: http.StatusInternalServerError,
	} {
		if got := stop(store, body); got != want {
			t.Errorf("%s: status = %d, want %d", body, got, want)
		}
	}
	if got := list(t, store, "prod"); len(got) != 1 || got[0].Status != RUNNING {
		t.Errorf("forwards = %+v, want it still running", got)
	}
}

func TestOneForwardCanBeLookedUp(t *testing.T) {
	store := stored(forward("prod", "a"))

	for query, want := range map[string]int{
		"cluster=prod&id=a":    http.StatusOK,
		"cluster=prod&id=z":    http.StatusNotFound,
		"cluster=staging&id=a": http.StatusNotFound,
		"cluster=prod":         http.StatusBadRequest,
		"id=a":                 http.StatusBadRequest,
	} {
		response := httptest.NewRecorder()
		GetPortForwardByID(store, response, httptest.NewRequest(http.MethodGet, "/?"+query, nil))
		if response.Code != want {
			t.Errorf("%s: status = %d, want %d", query, response.Code, want)
		}
		if want == http.StatusOK && !strings.Contains(response.Body.String(), `"pod":"web-1"`) {
			t.Errorf("%s: answer = %s", query, response.Body)
		}
	}
}

func TestIncompleteForwardIsNotStarted(t *testing.T) {
	store, contexts := stored(), testcluster.New(t).Store("prod")

	for body, want := range map[string]int{
		`not json`: http.StatusBadRequest,
		`{"pod":"web-1","targetPort":"80","cluster":"prod"}`:                    http.StatusBadRequest,
		`{"namespace":"shop","targetPort":"80","cluster":"prod"}`:               http.StatusBadRequest,
		`{"namespace":"shop","pod":"web-1","cluster":"prod"}`:                   http.StatusBadRequest,
		`{"namespace":"shop","pod":"web-1","targetPort":"80"}`:                  http.StatusBadRequest,
		`{"namespace":"shop","pod":"web-1","targetPort":"80","cluster":"gone"}`: http.StatusInternalServerError,
	} {
		response := httptest.NewRecorder()
		StartPortForward(contexts, store, response, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
		if response.Code != want {
			t.Errorf("%s: status = %d, want %d: %s", body, response.Code, want, response.Body)
		}
	}
	if got := list(t, store, "prod"); len(got) != 0 {
		t.Errorf("forwards = %+v, want none", got)
	}
}
