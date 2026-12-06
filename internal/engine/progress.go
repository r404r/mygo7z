package engine

import "time"

const progressDrain = 25 * time.Millisecond

// progressRelay lets the stderr reader keep draining if a consumer stalls.
// A bounded queue preserves ordinary progress sequences and drops excess frames.
func progressRelay(consumer ProgressUpdateFunc) (ProgressUpdateFunc, func()) {
	if consumer == nil {
		return nil, func() {}
	}
	queue := make(chan ProgressUpdate, 128)
	done := make(chan struct{})
	stop := make(chan struct{})
	go func() {
		defer close(done)
		for value := range queue {
			select {
			case <-stop:
				return
			default:
				consumer(value)
			}
		}
	}()
	return func(value ProgressUpdate) {
			select {
			case queue <- value:
			default:
			}
		}, func() {
			close(queue)
			timer := time.NewTimer(progressDrain)
			defer timer.Stop()
			select {
			case <-done:
			case <-timer.C:
				close(stop)
			}
		}
}
