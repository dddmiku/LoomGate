package upstream

import "testing"

// Trae's stream-level 4011 is a transient rate limit, unlike 3004/4022 which
// are determined by the request body. Only the former is worth another account.
func TestStreamRateLimitRejectionIsRetryable(t *testing.T) {
	err := &StreamError{
		Code:    "upstream_error",
		Message: "We're sorry, your requests have exceeded the rate limit. Please wait and try again later.",
		Upstream: map[string]any{
			"code":    float64(StreamRateLimitCode),
			"message": "We're sorry, your requests have exceeded the rate limit. Please wait and try again later.",
		},
	}
	rejection := StreamUpstreamRejection(err)
	if rejection == nil || !rejection.IsRateLimit() {
		t.Fatal("4011 stream rejection must be classified as a retryable rate limit")
	}
	for _, code := range []int{PromptTooLongCode, 3004} {
		if (&UpstreamRejection{Code: code}).IsRateLimit() {
			t.Fatalf("code %d must not be classified as a retryable rate limit", code)
		}
	}
}
