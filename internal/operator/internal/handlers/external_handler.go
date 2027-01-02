package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"unicode"

	"github.com/agentkube/operator/pkg/kubeconfig"
	"github.com/agentkube/operator/pkg/logger"
	"github.com/gin-gonic/gin"
)

// ExternalURLHandler handles opening URLs in the system's default browser
func ExternalURLHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		// Get URL from query parameter
		urlParam := c.Query("url")
		if urlParam == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Missing 'url' query parameter"})
			return
		}

		// Validate URL
		_, err := url.ParseRequestURI(urlParam)
		if err != nil {
			// If URL doesn't have a scheme, try adding https://
			if !strings.HasPrefix(urlParam, "http://") && !strings.HasPrefix(urlParam, "https://") {
				urlParam = "https://" + urlParam
				// Validate again
				_, err = url.ParseRequestURI(urlParam)
				if err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid URL format"})
					return
				}
			} else {
				c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid URL format"})
				return
			}
		}

		// Open the URL in the default browser
		err = openBrowser(urlParam)
		if err != nil {
			logger.Log(logger.LevelError, nil, err, "opening browser")
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("Failed to open browser: %v", err)})
			return
		}

		c.JSON(http.StatusOK, gin.H{"message": fmt.Sprintf("Opened %s in default browser", urlParam)})
	}
}

// openBrowser opens the specified URL in the default browser
func openBrowser(urlToOpen string) error {
	var cmd *exec.Cmd

	switch runtime.GOOS {
	case "darwin": // macOS
		cmd = exec.Command("open", urlToOpen)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", urlToOpen)
	default: // Linux and others
		// Try common browsers in order
		browsers := []string{"xdg-open", "google-chrome", "firefox", "chromium-browser", "brave-browser"}

		for _, browser := range browsers {
			if _, err := exec.LookPath(browser); err == nil {
				cmd = exec.Command(browser, urlToOpen)
				break
			}
		}

		if cmd == nil {
			return fmt.Errorf("no browser found on the system")
		}
	}

	return cmd.Start()
}

// ExternalShellHandler handles running commands in external terminal with kubernetes context
func ExternalShellHandler(kubeConfigStore kubeconfig.ContextStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Get cluster name from path parameter
		clusterName := c.Param("clusterName")
		if clusterName == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Missing cluster name"})
			return
		}

		// Get command from request body
		var requestData struct {
			Command string `json:"command" binding:"required"`
		}

		if err := c.ShouldBindJSON(&requestData); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Invalid request: %v", err)})
			return
		}

		if requestData.Command == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Command cannot be empty"})
			return
		}

		// Get context for the cluster to prepare kubectl commands
		cluster, err := kubeConfigStore.GetContext(clusterName)
		if err != nil {
			logger.Log(logger.LevelError, nil, err, "getting context for external shell")
			c.JSON(http.StatusNotFound, gin.H{"error": fmt.Sprintf("Context not found: %v", err)})
			return
		}

		kubeCommand, err := kubectlCommandFor(cluster, requestData.Command, runtime.GOOS)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		// Open terminal and run the command
		err = openTerminalWithCommand(kubeCommand)
		if err != nil {
			logger.Log(logger.LevelError, map[string]string{
				"command": kubeCommand,
				"os":      runtime.GOOS,
			}, err, "opening terminal")
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("Failed to open terminal: %v", err)})
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"message": "Command executed in external terminal",
			"cluster": clusterName,
			"command": requestData.Command,
		})
	}
}

// kubectlCommandFor adds the cluster to a kubectl command that will be typed in a terminal.
// The cluster is chosen for this command only, so kubectl's current context stays as it is.
// The command is split at its spaces and each part is passed to kubectl as it is, so quotes,
// variables and other shell features do not work in it.
func kubectlCommandFor(cluster *kubeconfig.Context, command, goos string) (string, error) {
	arguments, isKubectl := strings.CutPrefix(strings.TrimSpace(command), "kubectl ")
	if !isKubectl {
		return "", fmt.Errorf("only kubectl commands can be run")
	}

	words := []string{"kubectl"}
	for _, option := range cluster.KubectlArgs() {
		quoted, err := quoteForShell(option, goos)
		if err != nil {
			return "", err
		}
		words = append(words, quoted)
	}

	for _, word := range strings.Fields(arguments) {
		if !plainWord.MatchString(word) {
			quoted, err := quoteForShell(word, goos)
			if err != nil {
				return "", err
			}
			word = quoted
		}
		words = append(words, word)
	}

	return strings.Join(words, " "), nil
}

// plainWord matches text that means the same with and without quotes in every shell.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@+=:,./-]+$`)

// quoteForShell returns text as a single word for the system's shell.
func quoteForShell(text, goos string) (string, error) {
	if strings.ContainsFunc(text, unicode.IsControl) {
		return "", fmt.Errorf("%q cannot be used in a terminal", text)
	}

	if goos == "windows" {
		if strings.ContainsAny(text, `"%`) {
			return "", fmt.Errorf("%q cannot be used in a Windows terminal", text)
		}

		// A backslash before the closing quote would cancel it, unless it is doubled.
		ending := text[len(strings.TrimRight(text, `\`)):]
		return `"` + text + ending + `"`, nil
	}

	if plainWord.MatchString(text) {
		return text, nil
	}

	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'", nil
}

// openTerminalWithCommand opens a terminal and runs the specified command
func openTerminalWithCommand(command string) error {
	cmd, err := terminalCommand(command)
	if err != nil {
		return err
	}

	// Some Linux terminals only return once their window is closed
	if runtime.GOOS == "linux" {
		if err := cmd.Start(); err != nil {
			return err
		}
		go cmd.Wait()
		return nil
	}

	return cmd.Run()
}
