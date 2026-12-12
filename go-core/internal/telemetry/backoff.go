package telemetry

import "time"

func Backoff(attempt int) time.Duration {
	switch attempt {
	case 0:
		return time.Minute
	case 1:
		return 5 * time.Minute
	default:
		return 15 * time.Minute
	}
}
