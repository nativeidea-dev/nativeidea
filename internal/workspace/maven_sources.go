package workspace

import (
	"context"
	"strings"
)

// MavenDownloadSourcesOptions configures a Maven dependency sources (and optional javadocs) download.
type MavenDownloadSourcesOptions struct {
	Settings       MavenExecutionSettings
	Executable     string
	Directory      string
	IncludeJavadoc bool
	Environment    []string
	OutputEncoding string
}

// DownloadMavenSources invokes Maven's dependency:sources goal (and optionally javadocs)
// using the project's Maven wrapper or configured Maven installation, enforcing project trust.
func (f *Folder) DownloadMavenSources(ctx context.Context, opts MavenDownloadSourcesOptions, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	executable := strings.TrimSpace(opts.Executable)
	if executable == "" {
		executable = "mvn"
	}
	directory := strings.TrimSpace(opts.Directory)
	if directory == "" {
		directory = "."
	}
	args := []string{"dependency:sources"}
	if opts.IncludeJavadoc {
		args = append(args, "dependency:resolve", "-Dclassifier=javadoc")
	}
	return f.RunMaven(ctx, opts.Settings, executable, args, directory, opts.Environment, opts.OutputEncoding, emit)
}
