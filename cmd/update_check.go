package cmd

import (
	"fmt"
	"os"
	"os/exec"

	"github.com/marcus/td/internal/version"
)

const updateCacheArg = "--internal-update-cache"

// A separate short-lived process lets even fast commands refresh the cache
// without waiting for the network. Its streams are disconnected from the CLI.
func startUpdateCacheRefresh() {
	executable, err := os.Executable()
	if err != nil {
		return
	}
	child := exec.Command(executable, updateCacheArg)
	if child.Start() == nil {
		go func() { _ = child.Wait() }()
	}
}

func automaticUpdateCheck(refresh func()) {
	if version.IsDevelopmentVersion(versionStr) {
		return
	}
	cached, err := version.LoadCache()
	if err != nil || !version.IsCacheValid(cached, versionStr) {
		refresh()
		return
	}
	if cached.HasUpdate && version.UpdateCommand(cached.LatestVersion) != "" {
		fmt.Fprintf(os.Stderr, "Update available: %s → %s (run td version --check)\n", versionStr, cached.LatestVersion)
	}
}
