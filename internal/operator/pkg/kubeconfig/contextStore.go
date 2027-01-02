package kubeconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/agentkube/operator/pkg/cache"
	"github.com/agentkube/operator/pkg/logger"
)

// ContextStore is an interface for storing and retrieving contexts.
type ContextStore interface {
	AddContext(agentkubeContext *Context) error
	GetContexts() ([]*Context, error)
	GetContext(name string) (*Context, error)
	RemoveContext(name string) error
	RenameContext(oldName, newName string) error
	ForgetContext(name string) error
	UseSavedNames(file string, paths []string) error
	AddContextWithKeyAndTTL(agentkubeContext *Context, key string, ttl time.Duration) error
	UpdateTTL(key string, ttl time.Duration) error
}

// ErrNameTaken is returned when another context is already listed under a name.
var ErrNameTaken = errors.New("another context already uses this name")

type contextStore struct {
	cache cache.Cache[*Context]

	// lock keeps choosing a name and storing the context under it as one step.
	lock  sync.Mutex
	names savedNames
}

// NewContextStore creates a new ContextStore.
func NewContextStore() ContextStore {
	cache := cache.New[*Context]()

	return &contextStore{
		cache: cache,
		names: savedNames{byOrigin: map[origin]string{}},
	}
}

// UseSavedNames keeps the names of imported contexts in the given file, and lists the
// contexts in the given kubeconfig files under the names saved there. Call it before
// loading any contexts.
func (c *contextStore) UseSavedNames(file string, paths []string) error {
	c.lock.Lock()
	defer c.lock.Unlock()

	names, err := loadSavedNames(file, paths)
	c.names = names

	return err
}

// AddContext adds a context to the store. A context from a file replaces only the same
// context from the same file. If its name belongs to another one it is given a new name,
// which is set on the context.
func (c *contextStore) AddContext(agentkubeContext *Context) error {
	c.lock.Lock()
	defer c.lock.Unlock()

	name := agentkubeContext.Name

	if agentkubeContext.KubeContext != nil && agentkubeContext.KubeContext.Extensions != nil {
		if info, ok := agentkubeContext.KubeContext.Extensions["agentkube_info"]; ok {
			// Convert the runtime.Unknown object to a byte slice
			unknownBytes, err := json.Marshal(info)
			if err != nil {
				return err
			}

			// Now, decode the byte slice into your desired struct
			var customObj CustomObject

			err = json.Unmarshal(unknownBytes, &customObj)
			if err != nil {
				return err
			}

			// If the custom name is set, use it as the context name
			if customObj.CustomName != "" {
				name = customObj.CustomName
			}
		}
	}

	if agentkubeContext.Path != "" && name == agentkubeContext.Name {
		name = c.chooseName(agentkubeContext)
		agentkubeContext.Name = name

		if agentkubeContext.Source == DynamicCluster {
			if err := c.names.set(agentkubeContext.origin(), name); err != nil {
				// The cluster still works, but may be listed differently after a restart
				logger.Log(logger.LevelError, map[string]string{"contextName": name}, err, "saving context name")
			}
		}
	}

	return c.cache.Set(context.Background(), name, agentkubeContext)
}

// chooseName returns the name to list a context under. A context keeps the name it has
// now, or had before the last restart, for as long as that name is free.
func (c *contextStore) chooseName(added *Context) string {
	id := added.origin()
	wanted := added.Name
	namedAfterSource := wanted != makeDNSFriendly(added.RealName())

	if saved, ok := c.names.byOrigin[id]; ok {
		wanted = saved
	}

	stored, err := c.cache.GetAll(context.Background(), nil)
	if err == nil {
		for name, existing := range stored {
			if existing.origin() == id {
				wanted = name
			}
		}
	}

	isFree := func(name string) bool {
		existing, taken := stored[name]

		return (!taken || existing.origin() == id) && !c.names.usedByAnother(name, id)
	}

	if !isFree(wanted) && !namedAfterSource {
		wanted += "@" + fileLabel(added.Path)
	}

	name := wanted
	for n := 2; !isFree(name); n++ {
		name = fmt.Sprintf("%s-%d", wanted, n)
	}

	return name
}

// RenameContext changes the name a context is listed under. Its file is not changed.
func (c *contextStore) RenameContext(oldName, newName string) error {
	c.lock.Lock()
	defer c.lock.Unlock()

	existing, err := c.GetContext(oldName)
	if err != nil {
		return err
	}

	id := existing.origin()
	if _, err := c.GetContext(newName); err == nil || c.names.usedByAnother(newName, id) {
		return ErrNameTaken
	}

	if existing.Path != "" && existing.Source == DynamicCluster {
		if err := c.names.set(id, newName); err != nil {
			return fmt.Errorf("error saving the new name: %v", err)
		}
	}

	renamed := *existing
	renamed.Name = newName

	if err := c.cache.Set(context.Background(), newName, &renamed); err != nil {
		return err
	}

	return c.cache.Delete(context.Background(), oldName)
}

// ForgetContext removes a context from the store and frees its name.
func (c *contextStore) ForgetContext(name string) error {
	c.lock.Lock()
	defer c.lock.Unlock()

	existing, err := c.GetContext(name)
	if err != nil {
		return err
	}

	if err := c.names.forget(existing.origin()); err != nil {
		logger.Log(logger.LevelError, map[string]string{"contextName": name}, err, "forgetting context name")
	}

	return c.RemoveContext(name)
}

// GetContexts returns all contexts in the store.
func (c *contextStore) GetContexts() ([]*Context, error) {
	contexts := []*Context{}

	contextMap, err := c.cache.GetAll(context.Background(), nil)
	if err != nil {
		return nil, err
	}

	// Debug logging for context retrieval
	logger.Log(logger.LevelInfo, map[string]string{"cacheSize": fmt.Sprintf("%d", len(contextMap))}, nil, "GetContexts: Retrieved from cache")

	for _, ctx := range contextMap {
		contexts = append(contexts, ctx)
		logger.Log(logger.LevelInfo, map[string]string{"contextName": ctx.Name, "source": fmt.Sprintf("%d", ctx.Source)}, nil, "GetContexts: Found context")
	}

	return contexts, nil
}

// GetContext returns a context from the store.
func (c *contextStore) GetContext(name string) (*Context, error) {
	context, err := c.cache.Get(context.Background(), name)
	if err != nil {
		return nil, err
	}

	return context, nil
}

// RemoveContext removes a context from the store. An imported context that comes back,
// for example when its file is complete again, gets the same name.
func (c *contextStore) RemoveContext(name string) error {
	logger.Log(logger.LevelInfo, map[string]string{"contextName": name}, nil, "RemoveContext: About to delete context")

	// Get cache size before deletion
	contextMap, _ := c.cache.GetAll(context.Background(), nil)
	logger.Log(logger.LevelInfo, map[string]string{"cacheSizeBefore": fmt.Sprintf("%d", len(contextMap))}, nil, "RemoveContext: Cache size before deletion")

	err := c.cache.Delete(context.Background(), name)

	// Get cache size after deletion
	contextMapAfter, _ := c.cache.GetAll(context.Background(), nil)
	logger.Log(logger.LevelInfo, map[string]string{"cacheSizeAfter": fmt.Sprintf("%d", len(contextMapAfter))}, nil, "RemoveContext: Cache size after deletion")

	return err
}

// AddContextWithKeyAndTTL adds a context to the store with a ttl.
func (c *contextStore) AddContextWithKeyAndTTL(agentkubeContext *Context, key string, ttl time.Duration) error {
	return c.cache.SetWithTTL(context.Background(), key, agentkubeContext, ttl)
}

// UpdateTTL updates the ttl of a context.
func (c *contextStore) UpdateTTL(key string, ttl time.Duration) error {
	return c.cache.UpdateTTL(context.Background(), key, ttl)
}
