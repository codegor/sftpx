package tray

import "sync"

// busyMarks says which project has an action in progress ("starting" or "stopping"); the menu shows it.
type busyMarks struct {
	mu sync.Mutex
	m  map[string]string
}

func (b *busyMarks) set(path, word string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[string]string{}
	}
	b.m[path] = word
}

func (b *busyMarks) clear(path string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.m, path)
}

func (b *busyMarks) snapshot() map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make(map[string]string, len(b.m))
	for k, v := range b.m {
		out[k] = v
	}
	return out
}

// runBatch runs f for every path, at most limit at a time, and returns the results in the order of paths.
func runBatch(paths []string, limit int, f func(path string) Result) []Result {
	out := make([]Result, len(paths))
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for i, p := range paths {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, p string) {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = f(p)
		}(i, p)
	}
	wg.Wait()
	return out
}

// balloon is one text the tray asks Windows to show; warn picks the warning icon instead of the information one.
type balloon struct {
	text string
	warn bool
}
