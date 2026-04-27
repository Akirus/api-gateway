package proxy

import (
	"sync"
	"time"

	"api-gateway-task/internal/config"
	"api-gateway-task/internal/metrics"
)

type breakerState string

const (
	breakerClosed   breakerState = "closed"
	breakerOpen     breakerState = "open"
	breakerHalfOpen breakerState = "half-open"
)

type circuitBreaker struct {
	mu sync.Mutex

	// upstream identifies which backend this breaker belongs to in metrics.
	upstream string
	// metrics records breaker transitions and current state for observability.
	metrics *metrics.HTTPMetrics

	// failureThreshold is the number of consecutive failures needed to open the breaker.
	failureThreshold int
	// openTimeout is the cooldown period before the breaker can try half-open probes again.
	openTimeout time.Duration
	// halfOpenMax is the number of concurrent probe requests allowed in half-open state.
	halfOpenMax int

	// state is the current breaker state for this upstream.
	state breakerState
	// consecutiveFailures counts failures seen while the breaker is closed.
	consecutiveFailures int
	// halfOpenInFlight tracks how many probe requests are currently using the half-open allowance.
	halfOpenInFlight int
	// openedAt marks when the breaker last transitioned to open.
	openedAt time.Time
}

func newCircuitBreaker(cfg config.ProxyConfig, upstream string, httpMetrics *metrics.HTTPMetrics) *circuitBreaker {
	breaker := &circuitBreaker{
		upstream:         upstream,
		metrics:          httpMetrics,
		failureThreshold: cfg.CBFailureThreshold,
		openTimeout:      cfg.CBOpenTimeout,
		halfOpenMax:      cfg.CBHalfOpenMaxRequests,
		state:            breakerClosed,
	}

	breaker.metrics.SetCircuitBreakerState(breaker.upstream, string(breaker.state))

	return breaker
}

func (b *circuitBreaker) Allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.state {
	case breakerClosed:
		return true
	case breakerOpen:
		// Open breakers reject traffic until the cooldown expires.
		if now.Sub(b.openedAt) < b.openTimeout {
			return false
		}

		// After the cooldown, the breaker moves to half-open and allows a limited probe.
		b.transitionTo(breakerHalfOpen)
		b.halfOpenInFlight = 0
		return b.allowHalfOpen()
	case breakerHalfOpen:
		// Half-open limits concurrent probe requests while the upstream is being tested.
		return b.allowHalfOpen()
	default:
		return false
	}
}

func (b *circuitBreaker) RecordSuccess() {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.state {
	case breakerClosed:
		// Any successful request in the closed state resets the consecutive failure counter.
		b.consecutiveFailures = 0
	case breakerHalfOpen:
		if b.halfOpenInFlight > 0 {
			b.halfOpenInFlight--
		}

		// A successful probe closes the breaker again and restores normal traffic flow.
		b.transitionTo(breakerClosed)
		b.consecutiveFailures = 0
	}
}

func (b *circuitBreaker) RecordFailure(now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.state {
	case breakerClosed:
		b.consecutiveFailures++
		if b.consecutiveFailures >= b.failureThreshold {
			b.open(now)
		}
	case breakerHalfOpen:
		if b.halfOpenInFlight > 0 {
			b.halfOpenInFlight--
		}
		// A failed probe immediately reopens the breaker without waiting for another threshold.
		b.open(now)
	}
}

// allowHalfOpen assumes b.mu is already held by the caller.
func (b *circuitBreaker) allowHalfOpen() bool {
	if b.halfOpenInFlight >= b.halfOpenMax {
		return false
	}

	b.halfOpenInFlight++
	return true
}

func (b *circuitBreaker) open(now time.Time) {
	// Opening the breaker starts a fresh cooldown window and clears probe bookkeeping.
	b.transitionTo(breakerOpen)
	b.openedAt = now
	b.consecutiveFailures = 0
	b.halfOpenInFlight = 0
}

func (b *circuitBreaker) transitionTo(next breakerState) {
	if b.state == next {
		return
	}

	previous := b.state
	b.state = next
	b.metrics.RecordCircuitBreakerTransition(b.upstream, string(previous), string(next))
	b.metrics.SetCircuitBreakerState(b.upstream, string(next))
}
