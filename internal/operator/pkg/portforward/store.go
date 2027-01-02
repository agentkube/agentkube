package portforward

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/agentkube/operator/pkg/cache"
	"github.com/agentkube/operator/pkg/logger"
)

const storeKeyPrefix = "PORT_FORWARD_"

// portforwardKeyGenerator generates a unique key
// based on the cluster name, id, service name, and pod name.
func portforwardKeyGenerator(p portForward) string {
	if p.ID != "" {
		return storeKeyPrefix + p.Cluster + p.ID
	}

	key := storeKeyPrefix + p.Cluster

	if p.Service != "" {
		key += p.Service
	} else if p.Pod != "" {
		key += p.Pod
	}

	return key
}

// portforwardStore stores a port forward in the cache.
func portforwardStore(cache cache.Cache[interface{}], p portForward) {
	key := portforwardKeyGenerator(p)

	err := cache.Set(context.Background(), key, p)
	if err != nil {
		logger.Log(logger.LevelError, nil, err, "storing portforward")
	}
}

// storeLock covers changes that read a forward and then write it back.
var storeLock sync.Mutex

// stopOrDeletePortForward closes a port forward. A stop keeps it in the list
// as stopped, and a delete removes it.
func stopOrDeletePortForward(cache cache.Cache[interface{}], cluster string, id string, isStopRequest bool) error {
	storeLock.Lock()
	defer storeLock.Unlock()

	forward, err := getPortForwardByID(cache, cluster, id)
	if err != nil {
		logger.Log(logger.LevelError, map[string]string{"cluster": cluster, "id": id},
			err, "getting portforward")

		return err
	}

	askToStop(forward.closeChan)

	if isStopRequest {
		forward.Status = STOPPED
		forward.Error = ""
		portforwardStore(cache, forward)

		return nil
	}

	err = cache.Delete(context.Background(), portforwardKeyGenerator(forward))
	if err != nil {
		logger.Log(logger.LevelError, map[string]string{"cluster": cluster, "id": id},
			err, "deleting portforward")
	}

	return err
}

// recordEnd marks a forward that ended by itself, with the reason. One that the
// user stopped, deleted or started again is left as it is.
func recordEnd(cache cache.Cache[interface{}], ended portForward, reason error) {
	storeLock.Lock()
	defer storeLock.Unlock()

	current, err := getPortForwardByID(cache, ended.Cluster, ended.ID)
	if err != nil || current.closeChan != ended.closeChan || current.Status != RUNNING {
		return
	}

	current.Status = STOPPED
	if reason != nil {
		current.Status = FAILED
		current.Error = reason.Error()
	}

	portforwardStore(cache, current)
}

// getPortForwardList returns a list of port forwards by its cluster name.
func getPortForwardList(cache cache.Cache[interface{}], cluster string) []portForward {
	portforwards, err := cache.GetAll(context.Background(), func(key string) bool {
		return strings.HasPrefix(key, storeKeyPrefix+cluster)
	})
	if err != nil {
		logger.Log(logger.LevelError, map[string]string{"cluster": cluster},
			err, "getting portforward list")

		return nil
	}

	portForwards := []portForward{}
	for _, v := range portforwards {
		// The key of "prod-eu" starts with "prod" as well.
		if forward, ok := v.(portForward); ok && forward.Cluster == cluster {
			portForwards = append(portForwards, forward)
		}
	}

	return portForwards
}

// getPortForwardByID returns a port forward by its cluster name and id.
func getPortForwardByID(cache cache.Cache[interface{}], cluster string, id string) (portForward, error) {
	cacheValue, err := cache.Get(context.Background(), storeKeyPrefix+cluster+id)
	if err != nil {
		return portForward{}, fmt.Errorf("failed to get portforward from cache: %v", err)
	}

	pf, ok := cacheValue.(portForward)
	if !ok {
		return portForward{}, fmt.Errorf("failed to convert cache value to portforward")
	}

	return pf, nil
}
