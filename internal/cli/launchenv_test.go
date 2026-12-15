package cli

import (
	"strings"
	"sync"
	"testing"
)

// Run is called from several goroutines at once by anything that embeds the CLI, and by
// TestOneWorkerAtATime, which overlaps a running worker with a second command. Each Run takes the
// environment `after` will hand its command at its start, so that has to be safe to do
// concurrently: this is the race detector's to find, and it reports an unguarded write here on
// every run (TestOneWorkerAtATime only hits it when the two Runs happen to be unordered).
func TestRunsOverlapWithoutRacingOnTheLaunchEnvironment(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // no real ~/.config/aivoicebus/env
	t.Cleanup(func() { setLaunchEnv(nil) })
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			var out, errOut strings.Builder
			Run([]string{"help"}, Streams{In: strings.NewReader(""), Out: &out, Err: &errOut})
			_ = commandEnv() // what `after` reads while another Run may be taking its snapshot
		}()
	}
	close(start)
	wg.Wait()
}
