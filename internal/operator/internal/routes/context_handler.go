package routes

import (
	"fmt"
	"sort"

	"github.com/agentkube/operator/pkg/kubeconfig"
	"github.com/agentkube/operator/pkg/logger"
	"github.com/gin-gonic/gin"
)

// SimplifiedContext is a minimal representation of a kubeconfig context
type SimplifiedContext struct {
	Name        string                 `json:"name"`
	Server      string                 `json:"server"`
	AuthType    string                 `json:"auth_type"`
	KubeContext map[string]string      `json:"kubeContext"`
	MetaData    map[string]interface{} `json:"meta_data"`
}

// HandleGetContexts handles the GET /contexts endpoint
func HandleGetContexts(kubeConfigStore kubeconfig.ContextStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		contexts, err := kubeConfigStore.GetContexts()
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}

		// Log context details for debugging
		logger.Log(logger.LevelInfo, map[string]string{"totalContexts": fmt.Sprintf("%d", len(contexts))}, nil, "HandleGetContexts called")
		for _, ctx := range contexts {
			logger.Log(logger.LevelInfo, map[string]string{"contextName": ctx.Name, "source": ctx.SourceStr()}, nil, "Context in store")
		}

		// Sort contexts by name for consistent ordering
		sort.Slice(contexts, func(i, j int) bool {
			return contexts[i].Name < contexts[j].Name
		})

		simplifiedContexts := make([]SimplifiedContext, 0, len(contexts))
		for _, ctx := range contexts {
			simplifiedContexts = append(simplifiedContexts, simplify(ctx))
		}

		c.JSON(200, simplifiedContexts)
	}
}

// HandleGetContextByName handles the GET /contexts/:name endpoint
func HandleGetContextByName(kubeConfigStore kubeconfig.ContextStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("name")
		ctx, err := kubeConfigStore.GetContext(name)
		if err != nil {
			c.JSON(404, gin.H{"error": "Context not found"})
			return
		}

		c.JSON(200, simplify(ctx))
	}
}

// simplify describes a context without the login stored with it. The original name and
// the kubeconfig in "origin" are what kubectl needs to reach the same cluster.
func simplify(ctx *kubeconfig.Context) SimplifiedContext {
	var authType string
	if ctx.AuthInfo != nil && ctx.AuthInfo.AuthProvider != nil {
		authType = "token"
	}

	clusterID := ctx.Name
	origin := map[string]interface{}{"source": ctx.SourceStr()}
	if ctx.Path != "" {
		clusterID = fmt.Sprintf("%s+%s", ctx.Path, ctx.RealName())
		origin = map[string]interface{}{"kubeconfig": ctx.Path}
	} else if ctx.Source == kubeconfig.DynamicCluster {
		clusterID = fmt.Sprintf("dynamic+%s", ctx.Name)
		origin = map[string]interface{}{"dynamic": true}
	}

	return SimplifiedContext{
		Name:     ctx.Name,
		Server:   ctx.Cluster.Server,
		AuthType: authType,
		KubeContext: map[string]string{
			"cluster": ctx.KubeContext.Cluster,
			"user":    ctx.KubeContext.AuthInfo,
		},
		MetaData: map[string]interface{}{
			"clusterID":    clusterID,
			"extensions":   map[string]interface{}{},
			"namespace":    ctx.KubeContext.Namespace,
			"origin":       origin,
			"originalName": ctx.RealName(),
			"source":       ctx.SourceStr(),
		},
	}
}
