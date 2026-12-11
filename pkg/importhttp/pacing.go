package importhttp

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

type StatusError struct {
	Operation  string
	Code       int
	RetryAfter string
}

func (failure *StatusError) Error() string {
	return fmt.Sprintf("%s: HTTP %d", failure.Operation, failure.Code)
}

func (failure *StatusError) RetryAt(now time.Time) time.Time {
	return retryTime(now, failure.RetryAfter)
}

type requestJob struct {
	request *http.Request
	reply   chan requestResult
}
type requestResult struct {
	response *http.Response
	err      error
}
type transport struct {
	stop <-chan struct{}
	jobs chan requestJob
}
type responseBody struct {
	io.ReadCloser
	done chan struct{}
}

func (body *responseBody) Close() error {
	err := body.ReadCloser.Close()
	select {
	case body.done <- struct{}{}:
	default:
	}
	return err
}

func NewClient(stop <-chan struct{}, interval time.Duration) (*http.Client, <-chan struct{}) {
	pacer := transport{stop: stop, jobs: make(chan requestJob)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		pacer.run(interval)
	}()
	return &http.Client{Timeout: 45 * time.Second, Transport: pacer}, done
}

func (pacer transport) RoundTrip(request *http.Request) (*http.Response, error) {
	boundary := request.Context()
	job := requestJob{request: request, reply: make(chan requestResult)}
	select {
	case <-pacer.stop:
		return nil, io.ErrClosedPipe
	case <-boundary.Done():
		return nil, boundary.Err()
	case pacer.jobs <- job:
	}
	select {
	case <-pacer.stop:
		return nil, io.ErrClosedPipe
	case <-boundary.Done():
		return nil, boundary.Err()
	case result := <-job.reply:
		return result.response, result.err
	}
}

func (pacer transport) run(interval time.Duration) {
	var nextRequest time.Time
	failureDelay := interval
	for {
		select {
		case <-pacer.stop:
			return
		case job := <-pacer.jobs:
			boundary := job.request.Context()
			if wait := time.Until(nextRequest); wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-pacer.stop:
					timer.Stop()
					return
				case <-boundary.Done():
					timer.Stop()
					continue
				case <-timer.C:
				}
			}
			if boundary.Err() != nil {
				continue
			}
			response, err := http.DefaultTransport.RoundTrip(job.request)
			now := time.Now()
			nextRequest = now.Add(interval)
			if err != nil || response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500 {
				failureDelay = min(30*time.Minute, 2*failureDelay)
				nextRequest = now.Add(failureDelay)
				if response != nil {
					nextRequest = maxTime(nextRequest, retryTime(now, response.Header.Get("Retry-After")))
				}
			} else {
				failureDelay = interval
			}
			var closed <-chan struct{}
			if response != nil {
				body := &responseBody{ReadCloser: response.Body, done: make(chan struct{}, 1)}
				response.Body = body
				closed = body.done
			}
			select {
			case job.reply <- requestResult{response: response, err: err}:
			case <-boundary.Done():
				if response != nil {
					_ = response.Body.Close()
				}
				continue
			case <-pacer.stop:
				if response != nil {
					_ = response.Body.Close()
				}
				return
			}
			if closed != nil {
				select {
				case <-closed:
				case <-boundary.Done():
				case <-pacer.stop:
					return
				}
			}
		}
	}
}

func maxTime(first, second time.Time) time.Time {
	if second.After(first) {
		return second
	}
	return first
}

func retryTime(now time.Time, header string) time.Time {
	if seconds, err := strconv.ParseInt(header, 10, 32); err == nil && seconds >= 0 {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	parsed, _ := http.ParseTime(header)
	return parsed
}
