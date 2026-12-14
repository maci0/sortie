package cli

import "path/filepath"

func tryLockBudget(dir string) (func(), error) {
	return lockJournalFile(filepath.Join(dir, "ledger.lock"))
}
