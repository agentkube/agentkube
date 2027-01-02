package handlers

import (
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/agentkube/operator/internal/multiplexer"
	"github.com/agentkube/operator/internal/stateless"
	"github.com/agentkube/operator/pkg/command"
	"github.com/agentkube/operator/pkg/config"
	"github.com/agentkube/operator/pkg/extensions"
	"github.com/agentkube/operator/pkg/kubeconfig"
	"github.com/agentkube/operator/pkg/logger"
	"github.com/gin-gonic/gin"
)

// WebSocketHandler is the shared multiplexer instance
var wsMultiplexer *multiplexer.Multiplexer

// ClusterManager is the shared cluster manager instance
var clusterManager *stateless.ClusterManager

// Command executor instance
var cmdExecutor *command.CommandExecutor

// InitializeWebSocketHandler initializes the WebSocket handler with the given kubeconfig store
func InitializeWebSocketHandler(kubeConfigStore kubeconfig.ContextStore, cfg config.Config) {
	wsMultiplexer = multiplexer.NewMultiplexer(kubeConfigStore)
	clusterManager = stateless.NewClusterManager(kubeConfigStore, cfg.EnableDynamicClusters)
}

// InitializeCommandExecutor initializes the command executor with the given kubeconfig store
func InitializeCommandExecutor(kubeConfigStore kubeconfig.ContextStore) {
	cmdExecutor = command.NewCommandExecutor(kubeConfigStore)
	logger.Log(logger.LevelInfo, nil, nil, "Command executor initialized")
}

// WebSocketHandler handles WebSocket connections
func WebSocketHandler(c *gin.Context) {
	if wsMultiplexer == nil {
		logger.Log(logger.LevelError, nil, nil, "WebSocket multiplexer not initialized")
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	// Handle the WebSocket connection
	wsMultiplexer.HandleClientWebSocket(c.Writer, c.Request)
}

// PingHandler handles the ping endpoint
func PingHandler(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"message": "pong",
	})
}

// HomeHandler handles the root endpoint
func HomeHandler(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"message": "Welcome to the API server",
	})
}

// ParseKubeConfigHandler handles requests to parse kubeconfig
func ParseKubeConfigHandler(c *gin.Context) {
	if clusterManager == nil {
		logger.Log(logger.LevelError, nil, nil, "Cluster manager not initialized")
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	clusterManager.ParseKubeConfig(c)
}

// ProxyHandler handles proxy requests to Kubernetes API
func ProxyHandler(c *gin.Context) {
	if clusterManager == nil {
		logger.Log(logger.LevelError, nil, nil, "Cluster manager not initialized")
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	contextKey, err := clusterManager.GetContextKeyFromRequest(c)
	if err != nil {
		logger.Log(logger.LevelError, nil, err, "getting context key")
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Get the context from the store
	context, err := clusterManager.GetContext(contextKey)
	if err != nil {
		logger.Log(logger.LevelError, map[string]string{"contextKey": contextKey}, err, "getting context")
		c.JSON(http.StatusNotFound, gin.H{"error": "Context not found"})
		return
	}

	// Extract only the path part that should be forwarded to the Kubernetes API
	path := c.Param("path")

	// Log the path for debugging
	logger.Log(logger.LevelInfo, map[string]string{
		"contextKey": contextKey,
		"path":       path,
		"fullPath":   c.Request.URL.Path,
	}, nil, "proxying request")

	// Modify the request path to only include the part after /clusters/{clusterName}
	c.Request.URL.Path = path

	// Proxy the request to the Kubernetes API
	if err := context.ProxyRequest(c.Writer, c.Request); err != nil {
		logger.Log(logger.LevelError, map[string]string{"contextKey": contextKey}, err, "proxying request")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to proxy request"})
		return
	}
}

// KubectlHandler handles requests to execute kubectl commands in a specific cluster
func KubectlHandler(c *gin.Context) {
	// Get cluster name directly from the URL path parameter
	clusterName := c.Param("clusterName")
	if clusterName == "" {
		logger.Log(logger.LevelError, nil, nil, "missing cluster name")
		c.JSON(http.StatusBadRequest, gin.H{"error": "Missing cluster name"})
		return
	}

	// Parse the command from request body
	var req struct {
		Command []string `json:"command"`
		Timeout int      `json:"timeout,omitempty"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		logger.Log(logger.LevelError, nil, err, "binding request")
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request format: " + err.Error()})
		return
	}

	// Create command request with the cluster context name
	cmdReq := command.CommandRequest{
		Context: clusterName,
		Command: req.Command,
		Timeout: req.Timeout,
	}

	// Execute the command
	result, err := cmdExecutor.ExecuteKubectlCommand(cmdReq)
	if err != nil {
		logger.Log(logger.LevelError, map[string]string{"clusterName": clusterName}, err, "executing command")
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Return the result directly (no need to wrap it again)
	c.JSON(http.StatusOK, result)
}

type KubeconfigUploadRequest struct {
	Content    string `json:"content" form:"content"`
	SourceName string `json:"sourceName" form:"sourceName"`
	TTL        int    `json:"ttl" form:"ttl"` // TTL in hours, 0 means no expiry
}

// KubeconfigUploadResponse represents the response for kubeconfig operations
type KubeconfigUploadResponse struct {
	Success       bool     `json:"success"`
	Message       string   `json:"message"`
	ContextsAdded []string `json:"contextsAdded,omitempty"`
	Errors        []string `json:"errors,omitempty"`
	FilePath      string   `json:"filePath,omitempty"`
}

// ContextDeleteResponse represents the response for context deletion operations
type ContextDeleteResponse struct {
	Success     bool   `json:"success"`
	Message     string `json:"message"`
	ContextName string `json:"contextName"`
	Source      string `json:"source"`            // "system" or "imported"
	Warning     string `json:"warning,omitempty"` // For system contexts
}

// ContextSource represents the source type of a kubeconfig context
type ContextSource int

const (
	SystemContext   ContextSource = iota // From ~/.kube/config
	ImportedContext                      // From ~/.agentkube/extra/...
)

// AgentKubeSettings represents the structure of ~/.agentkube/settings.json
type AgentKubeSettings struct {
	Kubeconfig struct {
		Path          string   `json:"path"`
		ExternalPaths []string `json:"externalPaths"`
	} `json:"kubeconfig"`
}

// UploadKubeconfigFileHandler handles file upload for kubeconfig
func UploadKubeconfigFileHandler(kubeConfigStore kubeconfig.ContextStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Get the file from form using Gin's built-in multipart handling
		header, err := c.FormFile("file")
		if err != nil {
			c.JSON(http.StatusBadRequest, KubeconfigUploadResponse{
				Success: false,
				Message: "No file uploaded or invalid file: " + err.Error(),
			})
			return
		}

		// Open the file
		file, err := header.Open()
		if err != nil {
			c.JSON(http.StatusBadRequest, KubeconfigUploadResponse{
				Success: false,
				Message: "Failed to open uploaded file: " + err.Error(),
			})
			return
		}
		defer file.Close()

		// Validate file extension
		ext := strings.ToLower(filepath.Ext(header.Filename))
		isValidExtension := ext == ".yaml" || ext == ".yml" || ext == ".json" || ext == ""
		isKubeconfigFile := strings.Contains(strings.ToLower(header.Filename), "config") ||
			strings.Contains(strings.ToLower(header.Filename), "kubeconfig")

		if !isValidExtension && !isKubeconfigFile {
			c.JSON(http.StatusBadRequest, KubeconfigUploadResponse{
				Success: false,
				Message: "Invalid file format. Please upload kubeconfig files (.yaml, .yml, .json) or files without extensions",
			})
			return
		}

		// Read file content
		content, err := readFileContent(file)
		if err != nil {
			c.JSON(http.StatusInternalServerError, KubeconfigUploadResponse{
				Success: false,
				Message: "Failed to read file content",
			})
			return
		}

		// Get optional parameters
		sourceName := c.DefaultPostForm("sourceName", strings.TrimSuffix(header.Filename, ext))

		ttlStr := c.DefaultPostForm("ttl", "0")
		ttlHours := 0
		if ttlStr != "" {
			fmt.Sscanf(ttlStr, "%d", &ttlHours)
		}

		// Process the kubeconfig content
		response := processKubeconfigContent(content, sourceName, ttlHours, kubeConfigStore)

		if response.Success {
			c.JSON(http.StatusOK, response)
		} else {
			c.JSON(http.StatusBadRequest, response)
		}
	}
}

// UploadKubeconfigContentHandler handles direct kubeconfig content upload
func UploadKubeconfigContentHandler(kubeConfigStore kubeconfig.ContextStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req KubeconfigUploadRequest

		// Try to bind JSON first, then form data
		if err := c.ShouldBindJSON(&req); err != nil {
			if err := c.ShouldBind(&req); err != nil {
				c.JSON(http.StatusBadRequest, KubeconfigUploadResponse{
					Success: false,
					Message: "Invalid request format",
				})
				return
			}
		}

		if req.Content == "" {
			c.JSON(http.StatusBadRequest, KubeconfigUploadResponse{
				Success: false,
				Message: "Kubeconfig content is required",
			})
			return
		}

		if req.SourceName == "" {
			req.SourceName = fmt.Sprintf("uploaded-%d", time.Now().Unix())
		}

		// Process the kubeconfig content
		response := processKubeconfigContent(req.Content, req.SourceName, req.TTL, kubeConfigStore)

		if response.Success {
			c.JSON(http.StatusOK, response)
		} else {
			c.JSON(http.StatusBadRequest, response)
		}
	}
}

// ListUploadedContextsHandler lists all contexts from uploaded kubeconfigs
func ListUploadedContextsHandler(kubeConfigStore kubeconfig.ContextStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		contexts, err := kubeConfigStore.GetContexts()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{
				"error": "Failed to retrieve contexts",
			})
			return
		}

		// Filter only uploaded/dynamic contexts
		var uploadedContexts []*kubeconfig.Context
		for _, ctx := range contexts {
			if ctx.Source == kubeconfig.DynamicCluster {
				uploadedContexts = append(uploadedContexts, ctx)
			}
		}

		c.JSON(http.StatusOK, gin.H{
			"contexts": uploadedContexts,
			"count":    len(uploadedContexts),
		})
	}
}

// ContextDeleteRequest represents the request body for context deletion
type ContextDeleteRequest struct {
	AllowSystemKubeconfigDeletion bool `json:"allowSystemKubeconfigDeletion"`
}

// ContextRenameRequest represents the request body for context rename
type ContextRenameRequest struct {
	Name string `json:"name" binding:"required"`
}

// ContextRenameResponse represents the response for context rename operations
type ContextRenameResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	OldName string `json:"oldName"`
	NewName string `json:"newName"`
	Source  string `json:"source"` // "system" or "imported"
}

// DeleteContextHandler deletes a kubeconfig context (system or imported) safely
func DeleteContextHandler(kubeConfigStore kubeconfig.ContextStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		contextName := c.Param("name")
		if contextName == "" {
			c.JSON(http.StatusBadRequest, ContextDeleteResponse{
				Success: false,
				Message: "Context name is required",
			})
			return
		}

		// Parse optional request body for deletion options
		var deleteRequest ContextDeleteRequest
		// If there's a request body, try to parse it, but don't fail if it's empty
		if c.Request.ContentLength > 0 {
			if err := c.ShouldBindJSON(&deleteRequest); err != nil {
				c.JSON(http.StatusBadRequest, ContextDeleteResponse{
					Success: false,
					Message: "Invalid request body: " + err.Error(),
				})
				return
			}
		}

		// Step 1: Check if context exists
		context, err := kubeConfigStore.GetContext(contextName)
		if err != nil {
			c.JSON(http.StatusNotFound, ContextDeleteResponse{
				Success:     false,
				Message:     "Context not found",
				ContextName: contextName,
			})
			return
		}

		// Step 2: Delete based on source type
		var response ContextDeleteResponse
		response.ContextName = contextName
		response.Success = true

		switch contextSource(context) {
		case SystemContext:
			if deleteRequest.AllowSystemKubeconfigDeletion {
				// Aggressive deletion - also remove from the kubeconfig file
				err = deleteSystemContextAggressive(context, kubeConfigStore)
				if err != nil {
					c.JSON(http.StatusInternalServerError, ContextDeleteResponse{
						Success:     false,
						Message:     "Failed to delete system context aggressively: " + err.Error(),
						ContextName: contextName,
						Source:      "system",
					})
					return
				}

				response.Source = "system"
				response.Message = fmt.Sprintf("Context '%s' deleted completely from system and Agentkube", contextName)
			} else {
				// Safe deletion - only from Agentkube
				err = kubeConfigStore.RemoveContext(contextName)
				if err != nil {
					c.JSON(http.StatusInternalServerError, ContextDeleteResponse{
						Success:     false,
						Message:     "Failed to delete system context: " + err.Error(),
						ContextName: contextName,
						Source:      "system",
					})
					return
				}

				response.Source = "system"
				response.Message = fmt.Sprintf("Context '%s' deleted successfully from Agentkube", contextName)
				response.Warning = "Context removed from Agentkube. It still exists in " + context.Path + " — remove manually if you want it gone system-wide."
			}

		case ImportedContext:
			message, err := deleteImportedContext(context, kubeConfigStore)
			if err != nil {
				c.JSON(http.StatusInternalServerError, ContextDeleteResponse{
					Success:     false,
					Message:     "Failed to delete imported context: " + err.Error(),
					ContextName: contextName,
					Source:      "imported",
				})
				return
			}

			response.Source = "imported"
			response.Message = message
		}

		c.JSON(http.StatusOK, response)
	}
}

// RenameContextHandler renames a kubeconfig context aggressively (both system and imported)
func RenameContextHandler(kubeConfigStore kubeconfig.ContextStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		oldName := c.Param("name")
		if oldName == "" {
			c.JSON(http.StatusBadRequest, ContextRenameResponse{
				Success: false,
				Message: "Context name is required",
			})
			return
		}

		var request ContextRenameRequest
		if err := c.ShouldBindJSON(&request); err != nil {
			c.JSON(http.StatusBadRequest, ContextRenameResponse{
				Success: false,
				Message: "Invalid request body: " + err.Error(),
			})
			return
		}

		// Validate new name
		if err := validateNewContextName(request.Name, kubeConfigStore); err != nil {
			c.JSON(http.StatusBadRequest, ContextRenameResponse{
				Success: false,
				Message: "Invalid new name: " + err.Error(),
				OldName: oldName,
			})
			return
		}

		// Check if old context exists
		context, err := kubeConfigStore.GetContext(oldName)
		if err != nil {
			c.JSON(http.StatusNotFound, ContextRenameResponse{
				Success: false,
				Message: "Context not found",
				OldName: oldName,
			})
			return
		}

		// Rename based on source type
		var response ContextRenameResponse
		response.OldName = oldName
		response.NewName = request.Name
		response.Success = true

		switch contextSource(context) {
		case SystemContext:
			newName, err := renameSystemContext(context, request.Name, kubeConfigStore)
			if err != nil {
				c.JSON(http.StatusInternalServerError, ContextRenameResponse{
					Success: false,
					Message: "Failed to rename system context: " + err.Error(),
					OldName: oldName,
					Source:  "system",
				})
				return
			}

			response.Source = "system"
			response.NewName = newName
			response.Message = fmt.Sprintf("Context renamed from '%s' to '%s' in Agentkube and in %s", oldName, newName, context.Path)

		case ImportedContext:
			err = kubeConfigStore.RenameContext(oldName, request.Name)
			if err != nil {
				c.JSON(http.StatusInternalServerError, ContextRenameResponse{
					Success: false,
					Message: "Failed to rename imported context: " + err.Error(),
					OldName: oldName,
					Source:  "imported",
				})
				return
			}

			response.Source = "imported"
			response.Message = fmt.Sprintf("Context renamed from '%s' to '%s' in Agentkube. Its file is not changed.", oldName, request.Name)
		}

		c.JSON(http.StatusOK, response)
	}
}

// removeExternalPathFromSettings removes a path from ~/.agentkube/settings.json externalPaths array
func removeExternalPathFromSettings(pathToRemove string) error {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("failed to get user home directory: %v", err)
	}

	settingsPath := filepath.Join(homeDir, ".agentkube", "settings.json")

	// Check if settings file exists
	if _, err := os.Stat(settingsPath); os.IsNotExist(err) {
		logger.Log(logger.LevelInfo, map[string]string{"settingsPath": settingsPath}, nil, "Settings file does not exist, nothing to clean up")
		return nil
	}

	// Read current settings
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		return fmt.Errorf("failed to read settings file: %v", err)
	}

	// Parse as generic map to preserve all fields
	var settings map[string]interface{}
	err = json.Unmarshal(data, &settings)
	if err != nil {
		return fmt.Errorf("failed to parse settings JSON: %v", err)
	}

	// Navigate to kubeconfig.externalPaths
	kubeconfig, ok := settings["kubeconfig"].(map[string]interface{})
	if !ok {
		logger.Log(logger.LevelInfo, nil, nil, "No kubeconfig section in settings, nothing to clean up")
		return nil
	}

	externalPaths, ok := kubeconfig["externalPaths"].([]interface{})
	if !ok {
		logger.Log(logger.LevelInfo, nil, nil, "No externalPaths array in settings, nothing to clean up")
		return nil
	}

	// Convert to string slice and filter out the path to remove
	var newPaths []string
	removed := false
	for _, path := range externalPaths {
		if pathStr, ok := path.(string); ok {
			if pathStr != pathToRemove {
				newPaths = append(newPaths, pathStr)
			} else {
				removed = true
				logger.Log(logger.LevelInfo, map[string]string{"removedPath": pathStr}, nil, "Removed external path from settings")
			}
		}
	}

	if !removed {
		logger.Log(logger.LevelInfo, map[string]string{"pathToRemove": pathToRemove}, nil, "Path not found in externalPaths, nothing to remove")
		return nil
	}

	// Update the externalPaths array
	var newPathsInterface []interface{}
	for _, path := range newPaths {
		newPathsInterface = append(newPathsInterface, path)
	}
	kubeconfig["externalPaths"] = newPathsInterface

	// Write back to file
	updatedData, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal updated settings: %v", err)
	}

	err = os.WriteFile(settingsPath, updatedData, 0644)
	if err != nil {
		return fmt.Errorf("failed to write updated settings: %v", err)
	}

	logger.Log(logger.LevelInfo, map[string]string{"pathToRemove": pathToRemove, "remainingPaths": fmt.Sprintf("%d", len(newPaths))}, nil, "Successfully updated settings file")
	return nil
}

func readFileContent(file multipart.File) (string, error) {
	content, err := io.ReadAll(file)
	if err != nil {
		return "", err
	}
	return string(content), nil
}

func AddKubeconfigPathHandler(kubeConfigStore kubeconfig.ContextStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Path string `json:"path" form:"path"`
		}

		if err := c.ShouldBind(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Invalid request format",
			})
			return
		}

		if req.Path == "" {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Path is required",
			})
			return
		}

		// Validate the path exists
		if _, err := os.Stat(req.Path); os.IsNotExist(err) {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Path does not exist",
			})
			return
		}

		// Try to load contexts from the path to validate it's a valid kubeconfig
		contexts, contextErrors, err := kubeconfig.LoadContextsFromFile(req.Path, kubeconfig.KubeConfig)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": fmt.Sprintf("Invalid kubeconfig file: %v", err),
			})
			return
		}

		if len(contexts) == 0 && len(contextErrors) > 0 {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "No valid contexts found in kubeconfig",
			})
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"success":      true,
			"message":      "Valid kubeconfig path",
			"contextCount": len(contexts),
			"path":         req.Path,
		})
	}
}

// AddKubeconfigFolderHandler validates and processes a folder containing kubeconfig files
func AddKubeconfigFolderHandler(kubeConfigStore kubeconfig.ContextStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			FolderPath string `json:"folderPath" form:"folderPath"`
		}

		if err := c.ShouldBind(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Invalid request format",
			})
			return
		}

		if req.FolderPath == "" {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Folder path is required",
			})
			return
		}

		// Check if folder exists
		info, err := os.Stat(req.FolderPath)
		if os.IsNotExist(err) {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Folder does not exist",
			})
			return
		}

		if !info.IsDir() {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Path is not a directory",
			})
			return
		}

		// Scan folder for kubeconfig files
		validFiles, totalContexts, errors := scanFolderForKubeconfigs(req.FolderPath)

		if len(validFiles) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":   "No valid kubeconfig files found in folder",
				"details": errors,
			})
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"success":      true,
			"message":      fmt.Sprintf("Found %d valid kubeconfig files", len(validFiles)),
			"validFiles":   validFiles,
			"contextCount": totalContexts,
			"errors":       errors,
		})
	}
}

// Helper function to scan folder for kubeconfigs
func scanFolderForKubeconfigs(folderPath string) ([]string, int, []string) {
	var validFiles []string
	var errors []string
	totalContexts := 0

	entries, err := os.ReadDir(folderPath)
	if err != nil {
		errors = append(errors, fmt.Sprintf("Failed to read directory: %v", err))
		return validFiles, totalContexts, errors
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		filePath := filepath.Join(folderPath, entry.Name())

		// load as kubeconfig
		contexts, _, err := kubeconfig.LoadContextsFromFile(filePath, kubeconfig.KubeConfig)
		if err != nil {
			// Skip files that aren't valid kubeconfigs
			continue
		}

		if len(contexts) > 0 {
			validFiles = append(validFiles, filePath)
			totalContexts += len(contexts)
		}
	}

	return validFiles, totalContexts, errors
}

func ClusterReportHandler(popeyeScanner *extensions.PopeyeScanner) gin.HandlerFunc {
	return func(c *gin.Context) {
		clusterName := c.Param("clusterName")
		if clusterName == "" {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Missing cluster name",
			})
			return
		}

		// Generate cluster report using Popeye library (uses shared scanner with mutex)
		report, err := popeyeScanner.GenerateClusterReport(clusterName)
		if err != nil {
			logger.Log(logger.LevelError, map[string]string{"cluster": clusterName}, err, "failed to generate cluster report")
			c.JSON(http.StatusInternalServerError, gin.H{
				"error": "Failed to generate cluster report: " + err.Error(),
			})
			return
		}

		// Return the report
		c.JSON(http.StatusOK, report)
	}
}

// check Popeye availability status
func PopeyeStatusHandler(popeyeScanner *extensions.PopeyeScanner) gin.HandlerFunc {
	return func(c *gin.Context) {
		status := popeyeScanner.CheckAvailability()

		c.JSON(http.StatusOK, gin.H{
			"available": status.Available,
			"version":   status.Version,
			"method":    status.Method,
			"error":     status.Error,
		})
	}
}
