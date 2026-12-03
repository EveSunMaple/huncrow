package app

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestGitAutoFetchSkipsRefreshWithoutUpstream(t *testing.T) {
	repo, _, _ := openCommitReadyGitRepo(t, map[string]string{"file.txt": "initial"})
	synctest.Test(t, func(t *testing.T) {
		var updates int
		w := &Workbench{set: settings.Defaults(), updateFn: func(func()) { updates++ }}
		w.trust.ctx = context.Background()
		w.set.GitAutoFetch = true
		rs := &repoState{repo: repo}
		w.syncGitAutoFetchAt(rs, 0)
		t.Cleanup(rs.autoFetch.stop)

		time.Sleep(gitAutoFetchInterval(true, true, w.set))
		synctest.Wait()
		if when, err := rs.autoFetch.last(); when.IsZero() || err != nil {
			t.Fatalf("auto-fetch last = (%v, %v); want a completed fetch without error", when, err)
		}
		if updates != 0 {
			t.Fatalf("skipped fetch requested %d UI updates", updates)
		}
	})
}
