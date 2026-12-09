package cmd

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/marcus/td/internal/agent"
	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/output"
	"github.com/marcus/td/internal/session"
	"github.com/marcus/td/internal/vcs"
	"github.com/spf13/cobra"
)

var initCmd = &cobra.Command{
	Use:     "init",
	Short:   "Initialize a new td project",
	Long:    `Creates the local .todos directory and SQLite database.`,
	GroupID: "system",
	RunE: func(cmd *cobra.Command, args []string) error {
		baseDir := getBaseDir()

		// Check if already initialized
		if _, err := os.Stat(filepath.Join(baseDir, ".todos")); err == nil {
			output.Warning(".todos/ already exists at %s (using this project root)", baseDir)
			return nil
		}

		// Initialize database
		database, err := db.Initialize(baseDir)
		if err != nil {
			output.Error("failed to initialize database: %v", err)
			return err
		}
		defer func() { _ = database.Close() }()

		todosPath := filepath.Join(baseDir, ".todos")
		fmt.Printf("INITIALIZED %s\n", todosPath)

		// Add to .gitignore if in a git repo
		if vcs.Current().IsRepo() {
			gitignorePath := filepath.Join(baseDir, ".gitignore")
			addToGitignore(gitignorePath)
		}

		// Create session
		sess, err := session.GetOrCreate(database)
		if err != nil {
			output.Error("failed to create session: %v", err)
			return err
		}

		fmt.Printf("Session: %s\n", sess.ID)

		// Offer to add compact td guidance to the agent file.
		suggestAgentFileAddition(baseDir)

		return nil
	},
}

func addToGitignore(path string) {
	// Read existing content
	content, _ := os.ReadFile(path)
	contentStr := string(content)

	// Check if already present
	if strings.Contains(contentStr, ".todos/") {
		return
	}

	// Append to file with a section header
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()

	// Add newline if file doesn't end with one
	if len(contentStr) > 0 && !strings.HasSuffix(contentStr, "\n") {
		_, _ = f.WriteString("\n")
	}

	_, _ = f.WriteString("\n\n# td\n.todos/\n")
	fmt.Println("Added .todos/ to .gitignore")
}

func suggestAgentFileAddition(baseDir string) {
	fmt.Println()

	if outdatedPath := agent.OutdatedMarkedInstructionsFile(baseDir); outdatedPath != "" {
		fmt.Printf("Found older td guidance in %s. Update it?\n", filepath.Base(outdatedPath))
		fmt.Println()
		fmt.Println("Replacement text:")
		fmt.Println("---")
		fmt.Print(agent.InstructionText)
		fmt.Println("---")
		fmt.Println()
		fmt.Print("Update file? [y/N]: ")

		reader := bufio.NewReader(os.Stdin)
		response, _ := reader.ReadString('\n')
		response = strings.TrimSpace(strings.ToLower(response))
		if response == "y" || response == "yes" {
			if err := agent.InstallInstructions(outdatedPath); err != nil {
				output.Error("failed to update %s: %v", filepath.Base(outdatedPath), err)
			} else {
				output.Success("Updated td guidance in %s", filepath.Base(outdatedPath))
			}
		}
		return
	}

	// Check all agent files for existing td guidance (dedup).
	if agent.AnyFileHasTDInstructions(baseDir) {
		return // Already has td guidance somewhere
	}

	// Check for existing agent files
	foundFile := agent.DetectAgentFile(baseDir)

	if foundFile != "" {

		fmt.Printf("Found %s. Add compact td guidance?\n", filepath.Base(foundFile))
		fmt.Println()
		fmt.Println("Text to add:")
		fmt.Println("---")
		fmt.Print(agent.InstructionText)
		fmt.Println("---")
		fmt.Println()
		fmt.Print("Add to file? [y/N]: ")

		reader := bufio.NewReader(os.Stdin)
		response, _ := reader.ReadString('\n')
		response = strings.TrimSpace(strings.ToLower(response))

		if response == "y" || response == "yes" {
			if err := agent.InstallInstructions(foundFile); err != nil {
				output.Error("failed to update %s: %v", filepath.Base(foundFile), err)
			} else {
				output.Success("Added td guidance to %s", filepath.Base(foundFile))
			}
		}
	} else {
		// No agent file found, just show suggestion
		fmt.Println("Optional: add this compact td guidance to CLAUDE.md, AGENTS.md, or a similar agent file:")
		fmt.Println()
		fmt.Print(agent.InstructionText)
	}
}

func init() {
	rootCmd.AddCommand(initCmd)
}
