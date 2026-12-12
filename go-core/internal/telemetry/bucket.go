package telemetry

func DBBucket(v int64) string {
	switch {
	case v < 1000:
		return "<1k"
	case v < 10000:
		return "1k-10k"
	case v < 100000:
		return "10k-100k"
	default:
		return ">100k"
	}
}
func SyncOKBucket(v float64) string {
	switch {
	case v < 50:
		return "<50"
	case v < 90:
		return "50-90"
	default:
		return "90-100"
	}
}
func FirstSyncBucket(seconds int64, known bool) string {
	if !known {
		return "never"
	}
	switch {
	case seconds < 60:
		return "<1m"
	case seconds < 300:
		return "1m-5m"
	case seconds < 3600:
		return "5m-1h"
	default:
		return ">1h"
	}
}
func UptimeDaysBucket(days int64) string {
	switch {
	case days < 1:
		return "<1"
	case days < 8:
		return "1-7"
	case days < 31:
		return "8-30"
	default:
		return ">30"
	}
}
