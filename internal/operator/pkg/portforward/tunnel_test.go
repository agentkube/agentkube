package portforward

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentkube/operator/internal/testcluster"
	"github.com/agentkube/operator/pkg/cache"
	"k8s.io/apimachinery/pkg/runtime/schema"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// watched runs watchForward with quick checks. Ending is sent on the returned
// channel, as the real forwarder does, and done closes once the watch is over.
func watched(store cache.Cache[interface{}], pf portForward, checkPod func() error) (chan error, chan struct{}) {
	ended, done := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(done)
		watchForward(store, pf, ended, time.Millisecond, checkPod)
	}()

	return ended, done
}

func waitFor(t *testing.T, done <-chan struct{}) {
	t.Helper()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting after five seconds")
	}
}

func podIsFine() error { return nil }

func TestStartingAForwardThatCannotOpenSaysSo(t *testing.T) {
	store, contexts := stored(), testcluster.New(t).Store("prod")
	response, done := httptest.NewRecorder(), make(chan struct{})

	go func() {
		defer close(done)
		body := strings.NewReader(`{"namespace":"shop","pod":"gone","targetPort":"80","cluster":"prod"}`)
		StartPortForward(contexts, store, response, httptest.NewRequest(http.MethodPost, "/", body))
	}()
	waitFor(t, done)

	if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "could not start") {
		t.Errorf("answer = %d %s", response.Code, response.Body)
	}
	if got := list(t, store, "prod"); len(got) != 0 {
		t.Errorf("forwards = %+v, want none", got)
	}
}

func TestDeletingAForwardClosesItAndItStaysGone(t *testing.T) {
	running := forward("prod", "a")
	store := stored(running)
	ended, done := watched(store, running, podIsFine)

	if code := stop(store, `{"cluster":"prod","id":"a","stopOrDelete":false}`); code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	select {
	case <-running.closeChan:
	default:
		t.Fatal("the connection was not told to close")
	}

	ended <- nil
	waitFor(t, done)
	if got := list(t, store, "prod"); len(got) != 0 {
		t.Errorf("forwards = %+v, want none", got)
	}
}

func TestStoppingAForwardThatHasEndedDoesNotWait(t *testing.T) {
	store, done := stored(forward("prod", "a")), make(chan struct{})

	go func() {
		defer close(done)
		for range 3 {
			stop(store, `{"cluster":"prod","id":"a","stopOrDelete":true}`)
		}
	}()
	waitFor(t, done)
}

func TestDroppedConnectionIsShownWithItsReason(t *testing.T) {
	running := forward("prod", "a")
	store := stored(running)
	ended, done := watched(store, running, podIsFine)

	ended <- errors.New("lost connection to pod")
	waitFor(t, done)

	if got := list(t, store, "prod"); len(got) != 1 || got[0].Status != FAILED || got[0].Error != "lost connection to pod" {
		t.Errorf("forwards = %+v, want it shown as failed", got)
	}
}

func TestForwardOutlastsAFailedCheckButNotItsPod(t *testing.T) {
	running := forward("prod", "a")
	store := stored(running)
	checks := 0
	ended, done := watched(store, running, func() error {
		checks++
		if checks < 4 {
			return context.DeadlineExceeded
		}
		return apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "web-1")
	})

	<-running.closeChan
	ended <- nil
	waitFor(t, done)

	if checks != 4 {
		t.Errorf("closed after %d checks, want 4", checks)
	}
	if got := list(t, store, "prod"); len(got) != 1 || got[0].Status != FAILED || !strings.Contains(got[0].Error, "not found") {
		t.Errorf("forwards = %+v, want it shown as failed", got)
	}
}

func TestRestartedForwardIsNotMarkedByTheOldOne(t *testing.T) {
	old := forward("prod", "a")
	store := stored(old)
	portforwardStore(store, forward("prod", "a"))

	recordEnd(store, old, errors.New("lost connection to pod"))

	if got := list(t, store, "prod"); len(got) != 1 || got[0].Status != RUNNING {
		t.Errorf("forwards = %+v, want it still running", got)
	}
}

func TestSimilarClusterNamesAreKeptApart(t *testing.T) {
	store := stored(forward("prod", "a"), forward("prod-eu", "b"))

	if got := list(t, store, "prod"); len(got) != 1 || got[0].ID != "a" {
		t.Errorf("forwards = %+v, want only a", got)
	}
}

func TestForwardIsLookedUpByTheAddress(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/portforward/a?cluster=prod", nil)
	request.SetPathValue("id", "a")
	response := httptest.NewRecorder()

	GetPortForwardByID(stored(forward("prod", "a")), response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"id":"a"`) {
		t.Errorf("answer = %d %s", response.Code, response.Body)
	}
}
