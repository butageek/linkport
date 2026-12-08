//go:build !windows

package update

import "errors"

func InstallInBackground(checked *CheckResult, _, _ func()) error {
	if checked == nil || !checked.Available {
		return errors.New("no update is available")
	}
	return errors.New("in-place updates are installed by tools/install.ps1 on Windows")
}
