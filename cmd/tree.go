package cmd

import (
	"fmt"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/output"
	"github.com/marcus/td/internal/session"
	"github.com/spf13/cobra"
)

var treeCmd = &cobra.Command{
	Use:     "tree [issue-id]",
	Short:   "Visualize parent/child relationships",
	GroupID: "query",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		baseDir := getBaseDir()

		database, err := db.Open(baseDir)
		if err != nil {
			output.Error("%v", err)
			return err
		}
		defer func() { _ = database.Close() }()

		issueID := args[0]
		issue, err := database.GetIssue(issueID)
		if err != nil {
			output.Error("%v", err)
			return err
		}

		maxDepth, _ := cmd.Flags().GetInt("depth")
		jsonOutput := jsonMode(cmd)

		if jsonOutput {
			tree := buildTree(database, issueID, 0, maxDepth)
			return output.JSON(tree)
		}

		// Print root
		fmt.Printf("%s %s: %s\n", issue.Type, issue.ID, issue.Title)

		// Build and print children tree
		children := buildTreeNodes(database, issueID, 0, maxDepth)
		treeOutput := output.RenderTree(output.TreeNode{Children: children}, output.TreeRenderOptions{
			MaxDepth:   maxDepth,
			ShowStatus: true,
			ShowType:   true,
		})
		if treeOutput != "" {
			fmt.Println(treeOutput)
		}

		return nil
	},
}

// buildTreeNodes recursively builds TreeNode structure from database
func buildTreeNodes(database *db.DB, parentID string, depth int, maxDepth int) []output.TreeNode {
	if maxDepth > 0 && depth >= maxDepth {
		return nil
	}

	children, _ := database.ListIssues(db.ListIssuesOptions{
		ParentID: parentID,
	})

	nodes := make([]output.TreeNode, 0, len(children))
	for _, child := range children {
		node := output.TreeNode{
			ID:       child.ID,
			Title:    child.Title,
			Type:     child.Type,
			Status:   child.Status,
			Children: buildTreeNodes(database, child.ID, depth+1, maxDepth),
		}
		nodes = append(nodes, node)
	}
	return nodes
}

func buildTree(database *db.DB, issueID string, depth int, maxDepth int) map[string]interface{} {
	issue, err := database.GetIssue(issueID)
	if err != nil {
		return nil
	}

	// children is always present, on every node: a leaf (and a node cut off by
	// --depth) reports [] rather than dropping the key, so a caller can walk
	// the tree without testing for its existence at each step.
	node := map[string]interface{}{
		"id":       issue.ID,
		"title":    issue.Title,
		"type":     issue.Type,
		"status":   issue.Status,
		"priority": issue.Priority,
		"children": jsonList([]map[string]interface{}{}),
	}

	// A node at the --depth cut keeps the empty children it was seeded with:
	// its subtree was not walked, and the caller that asked for a depth limit
	// is the one that knows where the cut is.
	if maxDepth > 0 && depth >= maxDepth {
		return node
	}

	children, _ := database.ListIssues(db.ListIssuesOptions{
		ParentID: issueID,
	})

	childNodes := make([]map[string]interface{}, 0, len(children))
	for _, child := range children {
		childNode := buildTree(database, child.ID, depth+1, maxDepth)
		if childNode != nil {
			childNodes = append(childNodes, childNode)
		}
	}
	node["children"] = jsonList(childNodes)

	return node
}

var commentCmd = &cobra.Command{
	Use:     "comment [issue-id] \"text\"",
	Short:   "Add a comment to an issue (alias for 'comments add')",
	GroupID: "workflow",
	Args:    cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		baseDir := getBaseDir()

		database, err := db.Open(baseDir)
		if err != nil {
			output.Error("%v", err)
			return err
		}
		defer func() { _ = database.Close() }()

		sess, err := session.GetOrCreate(database)
		if err != nil {
			output.Error("%v", err)
			return err
		}

		issueID := args[0]
		text := scrubAgentText(cmd, args[1])

		// Verify issue exists
		_, err = database.GetIssue(issueID)
		if err != nil {
			output.Error("%v", err)
			return err
		}

		comment := &models.Comment{
			IssueID:   issueID,
			SessionID: sess.ID,
			Text:      text,
		}

		if err := database.AddComment(comment); err != nil {
			output.Error("failed to add comment: %v", err)
			return err
		}

		fmt.Printf("COMMENT ADDED %s\n", issueID)
		return nil
	},
}

var commentsCmd = &cobra.Command{
	Use:     "comments [issue-id]",
	Short:   "List comments for an issue",
	GroupID: "workflow",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		baseDir := getBaseDir()

		database, err := db.Open(baseDir)
		if err != nil {
			output.Error("%v", err)
			return err
		}
		defer func() { _ = database.Close() }()

		issueID := args[0]

		// Verify issue exists
		_, err = database.GetIssue(issueID)
		if err != nil {
			output.Error("%v", err)
			return err
		}

		comments, err := database.GetComments(issueID)
		if err != nil {
			output.Error("failed to get comments: %v", err)
			return err
		}

		if jsonMode(cmd) {
			return output.JSON(jsonList(comments))
		}

		for _, c := range comments {
			fmt.Printf("[%s] (%s) %s\n", c.CreatedAt.Format("2006-01-02 15:04"), c.SessionID, c.Text)
		}

		if len(comments) == 0 {
			fmt.Println("No comments")
		}

		return nil
	},
}

var commentsAddCmd = &cobra.Command{
	Use:   "add [issue-id] \"text\"",
	Short: "Add a comment to an issue",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		baseDir := getBaseDir()

		database, err := db.Open(baseDir)
		if err != nil {
			output.Error("%v", err)
			return err
		}
		defer func() { _ = database.Close() }()

		sess, err := session.GetOrCreate(database)
		if err != nil {
			output.Error("%v", err)
			return err
		}

		issueID := args[0]
		text := scrubAgentText(cmd, args[1])

		// Verify issue exists
		_, err = database.GetIssue(issueID)
		if err != nil {
			output.Error("%v", err)
			return err
		}

		comment := &models.Comment{
			IssueID:   issueID,
			SessionID: sess.ID,
			Text:      text,
		}

		if err := database.AddComment(comment); err != nil {
			output.Error("failed to add comment: %v", err)
			return err
		}

		fmt.Printf("COMMENT ADDED %s\n", issueID)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(treeCmd)
	rootCmd.AddCommand(commentCmd)
	rootCmd.AddCommand(commentsCmd)

	commentsCmd.AddCommand(commentsAddCmd)
	addAllowSecretsFlag(commentCmd)
	addAllowSecretsFlag(commentsAddCmd)

	treeCmd.Flags().Int("depth", 0, "Max depth (0=unlimited)")
}
