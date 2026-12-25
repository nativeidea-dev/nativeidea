package plugins

// InstallStage identifies the current phase of a plugin download, install,
// update, or rollback operation.
type InstallStage string

const (
	InstallStageResolving   InstallStage = "resolving"
	InstallStageDownloading InstallStage = "downloading"
	InstallStageVerifying   InstallStage = "verifying"
	InstallStageExtracting  InstallStage = "extracting"
	InstallStageInstalling  InstallStage = "installing"
	InstallStageRollingBack InstallStage = "rolling_back"
)

// InstallProgress reports stage and byte-level progress during a plugin
// download, install, update, or rollback operation.
type InstallProgress struct {
	PluginID        string
	Version         string
	Stage           InstallStage
	BytesDownloaded int64
	TotalBytes      int64 // <= 0 when total size is unknown
}

// ProgressFunc receives progress updates during plugin install, update, or
// rollback. Implementations must be safe to call from background goroutines.
type ProgressFunc func(InstallProgress)

func reportProgress(fn ProgressFunc, p InstallProgress) {
	if fn != nil {
		fn(p)
	}
}
