package vcs

import "testing"

// TestParseStatOutputBasic tests parsing git diff --stat output
func TestParseStatOutputBasic(t *testing.T) {
	output := ` file1.go | 10 ++++------
 file2.go | 5 +++++`

	changes := parseStatOutput(output)

	if len(changes) != 2 {
		t.Fatalf("Expected 2 file changes, got %d", len(changes))
	}

	if changes[0].Path != "file1.go" {
		t.Errorf("Expected 'file1.go', got %q", changes[0].Path)
	}
	if changes[0].Additions != 4 {
		t.Errorf("Expected 4 additions, got %d", changes[0].Additions)
	}
	if changes[0].Deletions != 6 {
		t.Errorf("Expected 6 deletions, got %d", changes[0].Deletions)
	}
}

// TestParseStatOutputEmpty tests parsing empty output
func TestParseStatOutputEmpty(t *testing.T) {
	changes := parseStatOutput("")
	if len(changes) != 0 {
		t.Errorf("Expected 0 changes from empty output, got %d", len(changes))
	}
}

// TestParseStatOutputWithSummary tests filtering out summary line
func TestParseStatOutputWithSummary(t *testing.T) {
	output := ` file.go | 3 +++
 2 files changed, 10 insertions(+), 5 deletions(-)`

	changes := parseStatOutput(output)

	// Should only get the file line, not the summary
	if len(changes) != 1 {
		t.Fatalf("Expected 1 file change (summary filtered), got %d", len(changes))
	}
}

// TestParseStatOutputAdditionsOnly tests file with only additions
func TestParseStatOutputAdditionsOnly(t *testing.T) {
	output := ` newfile.go | 50 ++++++++++++++++++++`

	changes := parseStatOutput(output)

	if len(changes) != 1 {
		t.Fatalf("Expected 1 change, got %d", len(changes))
	}
	if changes[0].Additions == 0 {
		t.Error("Expected additions > 0")
	}
	if changes[0].Deletions != 0 {
		t.Error("Expected 0 deletions for new file")
	}
}

// TestParseStatOutputDeletionsOnly tests file with only deletions
func TestParseStatOutputDeletionsOnly(t *testing.T) {
	output := ` oldfile.go | 30 ------------------------------`

	changes := parseStatOutput(output)

	if len(changes) != 1 {
		t.Fatalf("Expected 1 change, got %d", len(changes))
	}
	if changes[0].Additions != 0 {
		t.Error("Expected 0 additions for deleted content")
	}
	if changes[0].Deletions == 0 {
		t.Error("Expected deletions > 0")
	}
}

// TestGetStateInRepo tests GetState in a git repository
