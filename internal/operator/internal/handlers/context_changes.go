package handlers

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/agentkube/operator/pkg/kubeconfig"
	"github.com/agentkube/operator/pkg/logger"
)

// Deleting and renaming change the kubeconfig file first, and the list of contexts only
// once that has worked, so the two cannot disagree.

// validateNewContextName validates if the new context name is valid and available
func validateNewContextName(newName string, kubeConfigStore kubeconfig.ContextStore) error {
	// Check if name is empty
	if strings.TrimSpace(newName) == "" {
		return fmt.Errorf("new context name cannot be empty")
	}

	// Check for invalid characters
	if strings.Contains(newName, " ") || strings.Contains(newName, "/") || strings.Contains(newName, "\\") {
		return fmt.Errorf("context name contains invalid characters (spaces, slashes not allowed)")
	}

	// Check if name already exists
	_, err := kubeConfigStore.GetContext(newName)
	if err == nil {
		return fmt.Errorf("context name already exists")
	}

	return nil
}

func contextSource(context *kubeconfig.Context) ContextSource {
	if context.Source == kubeconfig.DynamicCluster {
		return ImportedContext
	}

	return SystemContext
}

// deleteSystemContextAggressive removes a system context from the user's own kubeconfig
// file as well as from Agentkube.
func deleteSystemContextAggressive(context *kubeconfig.Context, kubeConfigStore kubeconfig.ContextStore) error {
	if context.Path == "" {
		return fmt.Errorf("the kubeconfig file of this context is not known")
	}

	if err := kubeconfig.RemoveContextFromFile(context.RealName(), context.Path); err != nil {
		return fmt.Errorf("failed to remove context from %s: %v", context.Path, err)
	}

	return kubeConfigStore.RemoveContext(context.Name)
}

// renameSystemContext renames a system context in the user's own kubeconfig file and in
// Agentkube. It returns the name the context is now listed under.
func renameSystemContext(context *kubeconfig.Context, newName string, kubeConfigStore kubeconfig.ContextStore) (string, error) {
	if context.Path == "" {
		return "", fmt.Errorf("the kubeconfig file of this context is not known")
	}

	if err := kubeconfig.RenameContextInFile(context.RealName(), newName, context.Path); err != nil {
		return "", fmt.Errorf("failed to rename context in %s: %v", context.Path, err)
	}

	// The file watcher may have noticed the change already. Doing it again is harmless.
	if err := kubeConfigStore.RemoveContext(context.Name); err != nil {
		return "", fmt.Errorf("failed to remove old context from store: %v", err)
	}

	renamed := *context
	renamed.Name = newName
	renamed.OriginalName = newName
	if err := kubeConfigStore.AddContext(&renamed); err != nil {
		return "", fmt.Errorf("failed to add renamed context to store: %v", err)
	}

	return renamed.Name, nil
}

// deleteImportedContext removes an imported context and returns a message for the user.
// Agentkube's own copy of an uploaded file is changed. A file the user pointed Agentkube
// at is theirs, so that one is left as it is.
func deleteImportedContext(context *kubeconfig.Context, kubeConfigStore kubeconfig.ContextStore) (string, error) {
	isOurs, err := isUploadedFile(context.Path)
	if err != nil {
		return "", err
	}

	if !isOurs && context.Path != "" {
		if err := kubeConfigStore.RemoveContext(context.Name); err != nil {
			return "", fmt.Errorf("failed to remove context from store: %v", err)
		}

		return fmt.Sprintf("Context '%s' removed for now. It is still in %s, so it comes back when that file changes or "+
			"Agentkube restarts. To stop that, remove the file in Settings.", context.Name, context.Path), nil
	}

	if isOurs {
		if err := removeFromUploadedFile(context); err != nil {
			return "", err
		}
	}

	if err := kubeConfigStore.ForgetContext(context.Name); err != nil {
		return "", fmt.Errorf("failed to remove context from store: %v", err)
	}

	return fmt.Sprintf("Context '%s' deleted successfully", context.Name), nil
}

// removeFromUploadedFile removes a context from Agentkube's copy of an uploaded file, and
// the copy itself when that was its last context.
func removeFromUploadedFile(context *kubeconfig.Context) error {
	sharedFile, err := sharedUploadsFile()
	if err != nil {
		return err
	}

	if err := kubeconfig.RemoveContextFromFile(context.RealName(), context.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to remove context from %s: %v", context.Path, err)
	}

	if context.Path == sharedFile {
		return nil
	}

	if isEmpty, err := isConfigFileEmpty(context.Path); err == nil && isEmpty {
		if err := removeExternalPathFromSettings(context.Path); err != nil {
			logger.Log(logger.LevelWarn, map[string]string{"configPath": context.Path}, err, "Failed to remove path from settings.json")
		}

		if err := os.RemoveAll(filepath.Dir(context.Path)); err != nil {
			return fmt.Errorf("failed to remove uploaded file: %v", err)
		}
	}

	// Older versions kept a second copy of every upload in one shared file
	if _, err := os.Stat(sharedFile); err == nil {
		if err := kubeconfig.RemoveContextFromFile(context.RealName(), sharedFile); err != nil {
			logger.Log(logger.LevelInfo, map[string]string{"contextName": context.Name}, nil, "Context was not in the shared file")
		}
	}

	return nil
}
