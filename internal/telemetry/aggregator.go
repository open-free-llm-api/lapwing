package telemetry

import (
	"net/http"
	"sort"
	"sync"
	"time"
)

const (
	defaultLLMFlushPeriod       = 5 * time.Minute
	defaultShutdownFlushTimeout = 3 * time.Second
	maxLLMAggregateBuckets      = 64
	maxPendingRetryPayloads     = maxLLMAggregateBuckets * 2
	maxAggregateCount           = 100000000
	maxWindowSeconds            = 86400
	maxFlushAttempts            = 3
)

type llmUsageKey struct {
	ProviderName   string
	ProviderType   string
	ProviderSource string
	Agent          string
	Model          string
	Protocol       string
}

type llmUsageBucket struct {
	requestCount         int
	successCount         int
	errorCount           int
	streamCount          int
	failoverCount        int
	inputTokens          int64
	outputTokens         int64
	cachedTokens         int64
	totalTokens          int64
	durationSumMs        int64
	successDurationSumMs int64
	ttftSumMs            int64
	ttftCount            int
	statusCode           int
	mixedStatusCode      bool
	windowStartedAt      time.Time
}

type llmErrorKey struct {
	ProviderName   string
	ProviderType   string
	ProviderSource string
	Agent          string
	Model          string
	Protocol       string
	ErrorCategory  string
	ErrorCode      string
	StatusCode     int
}

type llmErrorBucket struct {
	errorCount      int
	failoverCount   int
	durationSumMs   int64
	streamCount     int
	windowStartedAt time.Time
}

type retryEvent struct {
	payload  EventPayload
	attempts int
}

type drainedUsageEntry struct {
	key    llmUsageKey
	bucket llmUsageBucket
}

type drainedErrorEntry struct {
	key    llmErrorKey
	bucket llmErrorBucket
}

// llmAggregator accumulates LLM proxy usage and error metrics in memory in O(1)
// with a hard cap of maxLLMAggregateBuckets (64) keys per map.
type llmAggregator struct {
	mu               sync.Mutex
	usage            map[llmUsageKey]*llmUsageBucket
	errors           map[llmErrorKey]*llmErrorBucket
	retries          []retryEvent
	hasUsageOverflow bool
	usageOverflowKey llmUsageKey
	hasErrorOverflow bool
	errorOverflowKey llmErrorKey
}

func newLLMAggregator() *llmAggregator {
	return &llmAggregator{
		usage:  make(map[llmUsageKey]*llmUsageBucket),
		errors: make(map[llmErrorKey]*llmErrorBucket),
	}
}

func (a *llmAggregator) hasPending() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.usage) > 0 || len(a.errors) > 0 || len(a.retries) > 0
}

func (a *llmAggregator) record(now time.Time, ev LLMRequestEvent) {
	isErr := !ev.Success || ev.StatusCode >= http.StatusBadRequest
	providerName := SanitizeProviderName(ev.ProviderName)
	providerType := NormalizeProviderType(ev.ProviderType)
	providerSource := NormalizeProviderSource(ev.ProviderSource)
	agent := NormalizeClientAgent(ev.Agent)
	model := SanitizeModel(ev.Model)
	protocol := NormalizeProtocol(ev.Protocol)
	statusCode := clampInt(ev.StatusCode, 0, maxStatusCode)

	inTok := int64(clampInt(ev.InputTokens, 0, maxSingleTokens))
	outTok := int64(clampInt(ev.OutputTokens, 0, maxSingleTokens))
	cachedTok := int64(clampInt(ev.CachedTokens, 0, maxSingleTokens))
	totalTok := int64(ev.TotalTokens)
	if totalTok <= 0 && (inTok > 0 || outTok > 0) {
		totalTok = inTok + outTok
	}
	if totalTok < 0 {
		totalTok = 0
	}
	durMs := int64(clampInt64ToInt(ev.DurationMs, 0, maxDurationMs))
	ttftMs := int64(clampInt64ToInt(ev.TTFTMs, 0, maxDurationMs))

	uKey := llmUsageKey{
		ProviderName:   providerName,
		ProviderType:   providerType,
		ProviderSource: providerSource,
		Agent:          agent,
		Model:          model,
		Protocol:       protocol,
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	ub := a.getOrCreateUsageBucketLocked(uKey, now)
	if ub.requestCount < maxAggregateCount {
		ub.requestCount++
	}
	if isErr {
		if ub.errorCount < maxAggregateCount {
			ub.errorCount++
		}
	} else {
		if ub.successCount < maxAggregateCount {
			ub.successCount++
		}
	}
	if ev.IsStream && ub.streamCount < maxAggregateCount {
		ub.streamCount++
	}
	if ev.FailoverUsed && ub.failoverCount < maxAggregateCount {
		ub.failoverCount++
	}
	ub.inputTokens = addClampedInt64(ub.inputTokens, inTok, maxSingleTokens)
	ub.outputTokens = addClampedInt64(ub.outputTokens, outTok, maxSingleTokens)
	ub.cachedTokens = addClampedInt64(ub.cachedTokens, cachedTok, maxSingleTokens)
	ub.totalTokens = addClampedInt64(ub.totalTokens, totalTok, maxTotalTokens)
	ub.durationSumMs += durMs
	if !isErr {
		ub.successDurationSumMs += durMs
		if ttftMs > durMs {
			ttftMs = durMs
		}
		if ttftMs > 0 {
			ub.ttftSumMs += ttftMs
			if ub.ttftCount < maxAggregateCount {
				ub.ttftCount++
			}
		}
	}
	if ub.requestCount == 1 {
		ub.statusCode = statusCode
	} else if statusCode != ub.statusCode {
		ub.mixedStatusCode = true
	}

	if isErr {
		eKey := llmErrorKey{
			ProviderName:   providerName,
			ProviderType:   providerType,
			ProviderSource: providerSource,
			Agent:          agent,
			Model:          model,
			Protocol:       protocol,
			ErrorCategory:  NormalizeErrorCategory(ev.ErrorCategory),
			ErrorCode:      SanitizeErrorCode(ev.ErrorCode),
			StatusCode:     statusCode,
		}
		eb := a.getOrCreateErrorBucketLocked(eKey, now)
		if eb.errorCount < maxAggregateCount {
			eb.errorCount++
		}
		if ev.FailoverUsed && eb.failoverCount < maxAggregateCount {
			eb.failoverCount++
		}
		if ev.IsStream && eb.streamCount < maxAggregateCount {
			eb.streamCount++
		}
		eb.durationSumMs += durMs
	}
}

func (a *llmAggregator) getOrCreateUsageBucketLocked(key llmUsageKey, now time.Time) *llmUsageBucket {
	if b, ok := a.usage[key]; ok {
		return b
	}
	if len(a.usage) >= maxLLMAggregateBuckets-1 {
		overflowKey := llmUsageKey{
			ProviderName:   key.ProviderName,
			ProviderType:   key.ProviderType,
			ProviderSource: key.ProviderSource,
			Agent:          key.Agent,
			Model:          "other",
			Protocol:       key.Protocol,
		}
		if b, ok := a.usage[overflowKey]; ok {
			return b
		}
		if len(a.usage) < maxLLMAggregateBuckets && !a.hasUsageOverflow {
			b := &llmUsageBucket{windowStartedAt: now}
			a.usage[overflowKey] = b
			a.usageOverflowKey = overflowKey
			a.hasUsageOverflow = true
			return b
		}
		if a.hasUsageOverflow {
			if b, ok := a.usage[a.usageOverflowKey]; ok {
				if a.usageOverflowKey != overflowKey {
					globalKey := llmUsageKey{Agent: "unknown", Model: "other", Protocol: ProtocolUnknown}
					if a.usageOverflowKey != globalKey {
						delete(a.usage, a.usageOverflowKey)
						if existingGlobal, gok := a.usage[globalKey]; gok {
							mergeUsageBucket(existingGlobal, b)
							b = existingGlobal
						} else {
							a.usage[globalKey] = b
						}
						a.usageOverflowKey = globalKey
					}
				}
				return b
			}
		}
		globalKey := llmUsageKey{Agent: "unknown", Model: "other", Protocol: ProtocolUnknown}
		b := &llmUsageBucket{windowStartedAt: now}
		a.usage[globalKey] = b
		a.usageOverflowKey = globalKey
		a.hasUsageOverflow = true
		return b
	}
	b := &llmUsageBucket{windowStartedAt: now}
	a.usage[key] = b
	return b
}

func (a *llmAggregator) getOrCreateErrorBucketLocked(key llmErrorKey, now time.Time) *llmErrorBucket {
	if b, ok := a.errors[key]; ok {
		return b
	}
	if len(a.errors) >= maxLLMAggregateBuckets-1 {
		overflowKey := llmErrorKey{
			ProviderName:   key.ProviderName,
			ProviderType:   key.ProviderType,
			ProviderSource: key.ProviderSource,
			Agent:          key.Agent,
			Model:          "other",
			Protocol:       key.Protocol,
			ErrorCategory:  key.ErrorCategory,
			ErrorCode:      "OTHER",
			StatusCode:     key.StatusCode,
		}
		if b, ok := a.errors[overflowKey]; ok {
			return b
		}
		if len(a.errors) < maxLLMAggregateBuckets && !a.hasErrorOverflow {
			b := &llmErrorBucket{windowStartedAt: now}
			a.errors[overflowKey] = b
			a.errorOverflowKey = overflowKey
			a.hasErrorOverflow = true
			return b
		}
		if a.hasErrorOverflow {
			if b, ok := a.errors[a.errorOverflowKey]; ok {
				if a.errorOverflowKey != overflowKey {
					globalKey := llmErrorKey{
						Agent:         "unknown",
						Model:         "other",
						Protocol:      ProtocolUnknown,
						ErrorCategory: ErrorCategoryUnknown,
						ErrorCode:     "OTHER",
					}
					if a.errorOverflowKey != globalKey {
						delete(a.errors, a.errorOverflowKey)
						if existingGlobal, gok := a.errors[globalKey]; gok {
							mergeErrorBucket(existingGlobal, b)
							b = existingGlobal
						} else {
							a.errors[globalKey] = b
						}
						a.errorOverflowKey = globalKey
					}
				}
				return b
			}
		}
		globalKey := llmErrorKey{
			Agent:         "unknown",
			Model:         "other",
			Protocol:      ProtocolUnknown,
			ErrorCategory: ErrorCategoryUnknown,
			ErrorCode:     "OTHER",
		}
		b := &llmErrorBucket{windowStartedAt: now}
		a.errors[globalKey] = b
		a.errorOverflowKey = globalKey
		a.hasErrorOverflow = true
		return b
	}
	b := &llmErrorBucket{windowStartedAt: now}
	a.errors[key] = b
	return b
}

func (a *llmAggregator) drain() ([]drainedUsageEntry, []drainedErrorEntry, []retryEvent) {
	a.mu.Lock()
	if len(a.usage) == 0 && len(a.errors) == 0 && len(a.retries) == 0 {
		a.mu.Unlock()
		return nil, nil, nil
	}
	usageMap := a.usage
	errorMap := a.errors
	retries := a.retries
	a.usage = make(map[llmUsageKey]*llmUsageBucket)
	a.errors = make(map[llmErrorKey]*llmErrorBucket)
	a.retries = nil
	a.hasUsageOverflow = false
	a.usageOverflowKey = llmUsageKey{}
	a.hasErrorOverflow = false
	a.errorOverflowKey = llmErrorKey{}
	a.mu.Unlock()

	usageEntries := make([]drainedUsageEntry, 0, len(usageMap))
	for k, v := range usageMap {
		usageEntries = append(usageEntries, drainedUsageEntry{key: k, bucket: *v})
	}
	sort.Slice(usageEntries, func(i, j int) bool {
		ki, kj := usageEntries[i].key, usageEntries[j].key
		if ki.ProviderName != kj.ProviderName {
			return ki.ProviderName < kj.ProviderName
		}
		if ki.Model != kj.Model {
			return ki.Model < kj.Model
		}
		if ki.Protocol != kj.Protocol {
			return ki.Protocol < kj.Protocol
		}
		if ki.Agent != kj.Agent {
			return ki.Agent < kj.Agent
		}
		if ki.ProviderSource != kj.ProviderSource {
			return ki.ProviderSource < kj.ProviderSource
		}
		return ki.ProviderType < kj.ProviderType
	})

	errorEntries := make([]drainedErrorEntry, 0, len(errorMap))
	for k, v := range errorMap {
		errorEntries = append(errorEntries, drainedErrorEntry{key: k, bucket: *v})
	}
	sort.Slice(errorEntries, func(i, j int) bool {
		ki, kj := errorEntries[i].key, errorEntries[j].key
		if ki.ProviderName != kj.ProviderName {
			return ki.ProviderName < kj.ProviderName
		}
		if ki.Model != kj.Model {
			return ki.Model < kj.Model
		}
		if ki.ErrorCategory != kj.ErrorCategory {
			return ki.ErrorCategory < kj.ErrorCategory
		}
		if ki.ErrorCode != kj.ErrorCode {
			return ki.ErrorCode < kj.ErrorCode
		}
		if ki.StatusCode != kj.StatusCode {
			return ki.StatusCode < kj.StatusCode
		}
		if ki.Agent != kj.Agent {
			return ki.Agent < kj.Agent
		}
		if ki.ProviderSource != kj.ProviderSource {
			return ki.ProviderSource < kj.ProviderSource
		}
		return ki.Protocol < kj.Protocol
	})

	return usageEntries, errorEntries, retries
}

// requeueRetries stores failed, already-built immutable EventPayloads in a
// bounded retry queue rather than merging them back into live aggregation maps.
// Keeping retries immutable preserves the original uuid, timestamp, distinct_id,
// and window_seconds while ensuring new traffic gets fresh buckets and uuids so
// ingestion deduplication can never drop subsequent windows.
func (a *llmAggregator) requeueRetries(entries []retryEvent) {
	if len(entries) == 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, entry := range entries {
		if entry.attempts >= maxFlushAttempts {
			continue
		}
		a.retries = append(a.retries, entry)
	}
	if overflow := len(a.retries) - maxPendingRetryPayloads; overflow > 0 {
		copy(a.retries, a.retries[overflow:])
		for i := maxPendingRetryPayloads; i < len(a.retries); i++ {
			a.retries[i] = retryEvent{}
		}
		a.retries = a.retries[:maxPendingRetryPayloads]
	}
}

func mergeUsageBucket(dst, src *llmUsageBucket) {
	if dst.requestCount == 0 {
		*dst = *src
		return
	}
	dst.requestCount = clampInt(dst.requestCount+src.requestCount, 0, maxAggregateCount)
	dst.successCount = clampInt(dst.successCount+src.successCount, 0, maxAggregateCount)
	dst.errorCount = clampInt(dst.errorCount+src.errorCount, 0, maxAggregateCount)
	dst.streamCount = clampInt(dst.streamCount+src.streamCount, 0, maxAggregateCount)
	dst.failoverCount = clampInt(dst.failoverCount+src.failoverCount, 0, maxAggregateCount)
	dst.inputTokens = addClampedInt64(dst.inputTokens, src.inputTokens, maxSingleTokens)
	dst.outputTokens = addClampedInt64(dst.outputTokens, src.outputTokens, maxSingleTokens)
	dst.cachedTokens = addClampedInt64(dst.cachedTokens, src.cachedTokens, maxSingleTokens)
	dst.totalTokens = addClampedInt64(dst.totalTokens, src.totalTokens, maxTotalTokens)
	dst.durationSumMs += src.durationSumMs
	dst.successDurationSumMs += src.successDurationSumMs
	dst.ttftSumMs += src.ttftSumMs
	dst.ttftCount = clampInt(dst.ttftCount+src.ttftCount, 0, maxAggregateCount)
	if src.mixedStatusCode || dst.statusCode != src.statusCode {
		dst.mixedStatusCode = true
	}
	if !src.windowStartedAt.IsZero() && (dst.windowStartedAt.IsZero() || src.windowStartedAt.Before(dst.windowStartedAt)) {
		dst.windowStartedAt = src.windowStartedAt
	}
}

func mergeErrorBucket(dst, src *llmErrorBucket) {
	if dst.errorCount == 0 {
		*dst = *src
		return
	}
	dst.errorCount = clampInt(dst.errorCount+src.errorCount, 0, maxAggregateCount)
	dst.failoverCount = clampInt(dst.failoverCount+src.failoverCount, 0, maxAggregateCount)
	dst.streamCount = clampInt(dst.streamCount+src.streamCount, 0, maxAggregateCount)
	dst.durationSumMs += src.durationSumMs
	if !src.windowStartedAt.IsZero() && (dst.windowStartedAt.IsZero() || src.windowStartedAt.Before(dst.windowStartedAt)) {
		dst.windowStartedAt = src.windowStartedAt
	}
}

func addClampedInt64(cur, delta int64, maxVal int) int64 {
	if delta <= 0 {
		return cur
	}
	limit := int64(maxVal)
	if cur >= limit || delta >= limit-cur {
		return limit
	}
	return cur + delta
}

func roundedAvgInt64(sum int64, count int) int {
	if count <= 0 || sum <= 0 {
		return 0
	}
	c := int64(count)
	avg := (sum + c/2) / c
	return clampInt64ToInt(avg, 0, maxDurationMs)
}

func computeWindowSeconds(startedAt, now time.Time) int {
	if startedAt.IsZero() || now.Before(startedAt) {
		return 1
	}
	secs := int(now.Sub(startedAt).Seconds())
	return clampInt(secs, 1, maxWindowSeconds)
}
