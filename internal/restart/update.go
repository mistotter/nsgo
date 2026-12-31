package restart

// startUpdate starts what applies a staged update once this process has exited, relaunching the app with args when relaunch is set, where the platform stages one (macOS, SetUpdate); started is false when none is pending.
var (
	startUpdate   func(args []string, relaunch bool) (started bool, err error)
	confirmUpdate func()
	markCleanExit func()
	awaitUpdate   func()
)

// FinishUpdate applies a staged update as the app quits without restarting, once this process has exited, where one is pending (SetUpdate on macOS): the user chose to update, so the next launch runs the new version. It does nothing elsewhere or with none pending.
func FinishUpdate() error {
	if startUpdate == nil {
		return nil
	}
	_, err := startUpdate(nil, false)
	return err
}

// ConfirmUpdate marks a newly launched update as started and removes any kept previous bundle and rollback marker (macOS). It is idempotent and does nothing where no rollback is pending or on platforms without launch rollback.
func ConfirmUpdate() {
	if confirmUpdate != nil {
		confirmUpdate()
	}
}

// MarkCleanExit records that this process is exiting normally so an early user quit before ConfirmUpdate does not count as a crash on launch (macOS). It does nothing once ConfirmUpdate has run, when no rollback is pending, or on platforms without launch rollback.
func MarkCleanExit() {
	if markCleanExit != nil {
		markCleanExit()
	}
}
