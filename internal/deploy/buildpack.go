// Package deploy implements the deployment pipeline.
//
// File: buildpack.go — buildpack detection for git deploys (F-D2 / F-D3, v0.2).
// Given the file list of a cloned repository, detect the Cloud-Native
// Buildpack builder that should build it. Pure heuristic: the first matching
// rule in priority order wins; basename comparison only, so it works from any
// listing source (git ls-tree, tar listing, agent walk).

package deploy

import "path/filepath"

// buildpackRule matches repository files to a buildpack builder id.
type buildpackRule struct {
	// files whose basename triggers this rule (any match wins).
	files []string
	// buildpack is the Cloud-Native Buildpack builder image id.
	buildpack string
}

// buildpackRules is in priority order: earlier rules win when several match.
var buildpackRules = []buildpackRule{
	{[]string{"composer.json"}, "heroku/php"},
	{[]string{"package.json"}, "heroku/nodejs"},
	{[]string{"requirements.txt", "setup.py", "pyproject.toml"}, "heroku/python"},
	{[]string{"go.mod"}, "heroku/go"},
	{[]string{"Gemfile"}, "heroku/ruby"},
	{[]string{"pom.xml", "build.gradle"}, "heroku/java"},
	{[]string{"index.html", "default.html"}, "heroku/static"},
}

// DetectBuildpack inspects repository file paths and returns the matching
// buildpack builder id, or ("", false) when nothing matches.
func DetectBuildpack(files []string) (string, bool) {
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		seen[filepath.Base(f)] = true
	}
	for _, rule := range buildpackRules {
		for _, name := range rule.files {
			if seen[name] {
				return rule.buildpack, true
			}
		}
	}
	return "", false
}
