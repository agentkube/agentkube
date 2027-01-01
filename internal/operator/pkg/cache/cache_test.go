package cache

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustGet(t *testing.T, c Cache[string], key, want string) {
	t.Helper()

	got, err := c.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("Get(%q): %v", key, err)
	}
	if got != want {
		t.Errorf("Get(%q) = %q, want %q", key, got, want)
	}
}

func mustBeGone(t *testing.T, c Cache[string], key string) {
	t.Helper()

	if got, err := c.Get(context.Background(), key); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get(%q) = %q, %v; want ErrNotFound", key, got, err)
	}
}

// letTimePass makes every stored value look older, so tests need not wait.
func letTimePass(c Cache[string], passed time.Duration) {
	store := c.(*cacheImpl[string])
	store.lock.Lock()
	defer store.lock.Unlock()

	for key, value := range store.store {
		if !value.expiresAt.IsZero() {
			value.expiresAt = value.expiresAt.Add(-passed)
			store.store[key] = value
		}
	}
}

func TestStoredValueCanBeReadReplacedAndDeleted(t *testing.T) {
	ctx := context.Background()
	c := New[string]()
	mustBeGone(t, c, "pod")

	for _, value := range []string{"first", "second"} {
		if err := c.Set(ctx, "pod", value); err != nil {
			t.Fatalf("Set: %v", err)
		}
		mustGet(t, c, "pod", value)
	}

	if err := c.Delete(ctx, "pod"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	mustBeGone(t, c, "pod")

	if err := c.Delete(ctx, "pod"); err != nil {
		t.Errorf("deleting a key that is not there: %v", err)
	}
}

func TestValueExpiresWhenItsTimeIsUp(t *testing.T) {
	ctx := context.Background()
	c := New[string]()
	_ = c.SetWithTTL(ctx, "short", "value", time.Hour)
	_ = c.Set(ctx, "forever", "value")

	letTimePass(c, 59*time.Minute)
	mustGet(t, c, "short", "value")

	letTimePass(c, 2*time.Minute)
	mustBeGone(t, c, "short")

	letTimePass(c, 365*24*time.Hour)
	mustGet(t, c, "forever", "value")
}

func TestReplacingAValueReplacesItsExpiry(t *testing.T) {
	ctx := context.Background()
	c := New[string]()
	_ = c.SetWithTTL(ctx, "key", "old", time.Minute)
	_ = c.Set(ctx, "key", "new")

	letTimePass(c, time.Hour)
	mustGet(t, c, "key", "new")
}

func TestUpdateTTLExtendsAValueFromNow(t *testing.T) {
	ctx := context.Background()
	c := New[string]()
	_ = c.SetWithTTL(ctx, "key", "value", time.Minute)

	letTimePass(c, 50*time.Second)
	if err := c.UpdateTTL(ctx, "key", time.Minute); err != nil {
		t.Fatalf("UpdateTTL: %v", err)
	}

	letTimePass(c, 50*time.Second)
	mustGet(t, c, "key", "value")

	letTimePass(c, 11*time.Second)
	mustBeGone(t, c, "key")

	if err := c.UpdateTTL(ctx, "missing", time.Minute); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateTTL on a missing key = %v, want ErrNotFound", err)
	}
}

func TestUpdateTTLDoesNotBringBackAnExpiredValue(t *testing.T) {
	ctx := context.Background()
	c := New[string]()
	_ = c.SetWithTTL(ctx, "key", "value", time.Minute)

	letTimePass(c, 2*time.Minute)
	_ = c.UpdateTTL(ctx, "key", time.Hour)
	mustBeGone(t, c, "key")
}

func TestGetAllFiltersByKeyAndLeavesOutExpiredValues(t *testing.T) {
	ctx := context.Background()
	c := New[string]()
	_ = c.Set(ctx, "pod/a", "1")
	_ = c.SetWithTTL(ctx, "pod/b", "2", time.Hour)
	_ = c.SetWithTTL(ctx, "pod/old", "3", time.Second)
	_ = c.Set(ctx, "node/a", "4")
	letTimePass(c, time.Minute)

	all, err := c.GetAll(ctx, nil)
	if err != nil {
		t.Fatalf("GetAll: %v", err)
	}
	if want := map[string]string{"pod/a": "1", "pod/b": "2", "node/a": "4"}; !reflect.DeepEqual(all, want) {
		t.Errorf("GetAll(nil) = %v, want %v", all, want)
	}

	pods, err := c.GetAll(ctx, func(key string) bool { return strings.HasPrefix(key, "pod/") })
	if err != nil {
		t.Fatalf("GetAll: %v", err)
	}
	if want := map[string]string{"pod/a": "1", "pod/b": "2"}; !reflect.DeepEqual(pods, want) {
		t.Errorf("GetAll(pods) = %v, want %v", pods, want)
	}
}

// The race detector does the checking here.
func TestCacheCanBeSharedBetweenRequests(t *testing.T) {
	ctx := context.Background()
	c := New[string]()

	var group sync.WaitGroup
	for i := range 20 {
		group.Add(1)
		go func() {
			defer group.Done()
			key := strconv.Itoa(i % 4)
			_ = c.SetWithTTL(ctx, key, key, time.Hour)
			if got, err := c.Get(ctx, key); err == nil && got != key {
				t.Errorf("Get(%q) = %q", key, got)
			}
			_, _ = c.GetAll(ctx, nil)
			_ = c.UpdateTTL(ctx, key, time.Hour)
			if i >= 16 {
				_ = c.Delete(ctx, key)
			}
		}()
	}
	group.Wait()
}
