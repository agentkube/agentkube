package handlers

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/agentkube/operator/pkg/kubeconfig"
	"github.com/agentkube/operator/pkg/logger"
	"k8s.io/client-go/tools/clientcmd"
)

// Each uploaded kubeconfig is kept as ~/.agentkube/kubeconfig/config_<source>_<time>/config.

const uploadFolderPrefix = "config_"

var uploadFolderName = regexp.MustCompile(`^config_(.+)_\d{8}_\d{6}(-\d+)?$`)

func processKubeconfigContent(content, sourceName string, ttlHours int, kubeConfigStore kubeconfig.ContextStore) KubeconfigUploadResponse {
	savedFilePath, err := saveUploadedKubeconfig(content, sourceName)
	if err != nil {
		return KubeconfigUploadResponse{
			Success: false,
			Message: fmt.Sprintf("Failed to save kubeconfig file: %v", err),
		}
	}

	contexts, contextErrors, err := kubeconfig.LoadContextsFromFile(savedFilePath, kubeconfig.DynamicCluster)
	if err != nil {
		os.RemoveAll(filepath.Dir(savedFilePath))
		return KubeconfigUploadResponse{
			Success: false,
			Message: fmt.Sprintf("Failed to load contexts from kubeconfig: %v", err),
		}
	}

	var successfulContexts []string
	var errors []string

	for _, ctx := range contexts {
		ctx.Name = uploadedContextName(sourceName, ctx.Name)

		addErr := kubeConfigStore.AddContext(&ctx)
		if addErr == nil && ttlHours > 0 {
			addErr = kubeConfigStore.UpdateTTL(ctx.Name, time.Duration(ttlHours)*time.Hour)
		}

		if addErr != nil {
			errors = append(errors, fmt.Sprintf("Failed to add context '%s': %v", ctx.OriginalName, addErr))
		} else {
			successfulContexts = append(successfulContexts, ctx.Name)
		}
	}

	for _, contextErr := range contextErrors {
		errors = append(errors, fmt.Sprintf("Context '%s': %v", contextErr.ContextName, contextErr.Error))
	}

	success := len(successfulContexts) > 0
	message := fmt.Sprintf("Added %d context(s), saved to %s", len(successfulContexts), savedFilePath)

	if len(errors) > 0 {
		if success {
			message += fmt.Sprintf(" with %d error(s)", len(errors))
		} else {
			message = "Failed to add any contexts"
			os.RemoveAll(filepath.Dir(savedFilePath))
		}
	}

	return KubeconfigUploadResponse{
		Success:       success,
		Message:       message,
		ContextsAdded: successfulContexts,
		Errors:        errors,
		FilePath:      savedFilePath,
	}
}

// uploadedContextName puts the name of the upload in front, because many files call their
// only context "default" or "admin".
func uploadedContextName(sourceName, contextName string) string {
	return fmt.Sprintf("%s-%s", cleanFileName(sourceName), contextName)
}

func getAgentKubeConfigDir() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get user home directory: %v", err)
	}

	kubeconfigDir := filepath.Join(homeDir, ".agentkube", "kubeconfig")

	// Create directory with proper permissions if it doesn't exist
	err = os.MkdirAll(kubeconfigDir, 0700)
	if err != nil {
		return "", fmt.Errorf("failed to create kubeconfig directory: %v", err)
	}

	return kubeconfigDir, nil
}

// saveUploadedKubeconfig stores an upload in a folder of its own and returns its path.
func saveUploadedKubeconfig(content, sourceName string) (string, error) {
	kubeconfigDir, err := getAgentKubeConfigDir()
	if err != nil {
		return "", err
	}

	config, err := clientcmd.Load([]byte(content))
	if err != nil {
		return "", fmt.Errorf("failed to parse kubeconfig: %v", err)
	}

	folder, err := createUploadFolder(kubeconfigDir, sourceName)
	if err != nil {
		return "", fmt.Errorf("failed to create source directory: %v", err)
	}

	err = kubeconfig.WriteToFile(*config, folder)
	if err != nil {
		os.RemoveAll(folder)
		return "", fmt.Errorf("failed to write kubeconfig file: %v", err)
	}

	return filepath.Join(folder, "config"), nil
}

// createUploadFolder makes a new folder, even for two uploads in the same second.
func createUploadFolder(kubeconfigDir, sourceName string) (string, error) {
	name := fmt.Sprintf("%s%s_%s", uploadFolderPrefix, cleanFileName(sourceName), time.Now().Format("20060102_150405"))
	folder := filepath.Join(kubeconfigDir, name)

	err := os.Mkdir(folder, 0700)
	for n := 2; errors.Is(err, os.ErrExist); n++ {
		folder = filepath.Join(kubeconfigDir, fmt.Sprintf("%s-%d", name, n))
		err = os.Mkdir(folder, 0700)
	}

	return folder, err
}

// cleanFileName removes invalid characters from filename
func cleanFileName(name string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(` /\:*?"<>|`, r) {
			return '_'
		}

		return r
	}, name)
}

// isConfigFileEmpty checks if a config file has no contexts left
func isConfigFileEmpty(configPath string) (bool, error) {
	config, err := clientcmd.LoadFromFile(configPath)
	if err != nil {
		return false, err
	}

	return len(config.Contexts) == 0, nil
}

// ListUploadedKubeconfigs lists all saved kubeconfig files
func ListUploadedKubeconfigs() ([]string, error) {
	kubeconfigDir, err := getAgentKubeConfigDir()
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(kubeconfigDir)
	if err != nil {
		return nil, fmt.Errorf("failed to read kubeconfig directory: %v", err)
	}

	var configs []string
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), uploadFolderPrefix) {
			configPath := filepath.Join(kubeconfigDir, entry.Name(), "config")
			if _, err := os.Stat(configPath); err == nil {
				configs = append(configs, configPath)
			}
		}
	}

	return configs, nil
}

// sharedUploadsFile is where older versions kept a second copy of every upload. It is not
// written any more, but may hold contexts that are in no other file.
func sharedUploadsFile() (string, error) {
	kubeConfigDir, err := getAgentKubeConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(kubeConfigDir, "config"), nil
}

// isUploadedFile reports whether a file is one of Agentkube's own copies.
func isUploadedFile(path string) (bool, error) {
	sharedFile, err := sharedUploadsFile()
	if err != nil {
		return false, err
	}

	folder := filepath.Dir(path)
	isInUploadFolder := filepath.Dir(folder) == filepath.Dir(sharedFile) &&
		strings.HasPrefix(filepath.Base(folder), uploadFolderPrefix)

	return path == sharedFile || isInUploadFolder, nil
}

// UseSavedContextNames lists imported contexts under the names they had before the last
// restart. Call it before loading any kubeconfig.
func UseSavedContextNames(kubeConfigStore kubeconfig.ContextStore, externalPaths []string) error {
	sharedFile, err := sharedUploadsFile()
	if err != nil {
		return err
	}

	uploads, err := ListUploadedKubeconfigs()
	if err != nil {
		return err
	}

	imported := append([]string{sharedFile}, uploads...)
	imported = append(imported, externalPaths...)

	return kubeConfigStore.UseSavedNames(filepath.Join(filepath.Dir(sharedFile), "names.json"), imported)
}

// LoadUploadedKubeconfigs loads every uploaded kubeconfig from ~/.agentkube
func LoadUploadedKubeconfigs(kubeConfigStore kubeconfig.ContextStore) error {
	uploads, err := ListUploadedKubeconfigs()
	if err != nil {
		logger.Log(logger.LevelError, nil, err, "listing uploaded kubeconfigs")
		return err
	}

	uploaded := map[string]bool{}
	for _, path := range uploads {
		sourceName := ""
		if match := uploadFolderName.FindStringSubmatch(filepath.Base(filepath.Dir(path))); match != nil {
			sourceName = match[1]
		}

		for _, ctx := range loadUploadedFile(path) {
			uploaded[ctx.OriginalName] = true
			if sourceName != "" {
				ctx.Name = uploadedContextName(sourceName, ctx.Name)
			}
			addUploadedContext(kubeConfigStore, ctx)
		}
	}

	sharedFile, err := sharedUploadsFile()
	if err != nil {
		return err
	}
	if _, err := os.Stat(sharedFile); err != nil {
		return nil
	}

	for _, ctx := range loadUploadedFile(sharedFile) {
		if !uploaded[ctx.OriginalName] {
			addUploadedContext(kubeConfigStore, ctx)
		}
	}

	return nil
}

// loadUploadedFile returns the contexts that can be used, and logs the others.
func loadUploadedFile(path string) []kubeconfig.Context {
	contexts, problems, err := kubeconfig.LoadContextsFromFile(path, kubeconfig.DynamicCluster)
	if err != nil {
		logger.Log(logger.LevelError, map[string]string{"configPath": path}, err, "loading uploaded kubeconfig")
	}
	for _, problem := range problems {
		logger.Log(logger.LevelError, map[string]string{"configPath": path, "contextName": problem.ContextName},
			problem.Error, "loading uploaded context")
	}

	return contexts
}

func addUploadedContext(kubeConfigStore kubeconfig.ContextStore, ctx kubeconfig.Context) {
	if err := kubeConfigStore.AddContext(&ctx); err != nil {
		logger.Log(logger.LevelError, map[string]string{"contextName": ctx.Name}, err, "adding uploaded context")
	}
}
