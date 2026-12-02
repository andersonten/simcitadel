package amqp

import "strings"

// The prefix argument of every function below is environment.namePrefix of SDD
// section 5.1. It marks every object that Citadel owns, as opposed to an object
// the application under test declares, and it keeps two environments that share
// a vhost apart.

// IsCitadelQueue reports whether a queue belongs to the Citadel environment
// with the given prefix rather than to the application. The spy queues, the
// lock queue and the unroutable queue all carry the prefix, so a check over
// app-owned queues can exclude them.
func IsCitadelQueue(prefix, name string) bool {
	return strings.HasPrefix(name, prefix)
}

// SpyQueueName returns the spy queue name for the given exchange.
// The format is "<prefix>spy.<exchange>" with dots in the exchange preserved.
func SpyQueueName(prefix, exchange string) string {
	return prefix + "spy." + exchange
}

// LockQueueName returns the name of the exclusive queue that serves as the environment lock.
func LockQueueName(prefix string) string {
	return prefix + "lock"
}

// UnroutableQueueName returns the name of the queue that catches unroutable messages.
func UnroutableQueueName(prefix string) string {
	return prefix + "unroutable"
}

// UnroutableExchangeName returns the alternate exchange name for unroutable messages.
func UnroutableExchangeName(prefix string) string {
	return prefix + "unroutable.ae"
}

// EnvironmentMarkerName returns the name of the exchange that marks a broker
// vhost as the test environment of SDD section 4.9. The exchange routes
// nothing. Its presence is the whole signal.
func EnvironmentMarkerName(prefix, environment string) string {
	return prefix + "environment." + environment
}

// ResetScope selects the queues of one environment inside its vhost, per step 3
// of SDD section 4.9. NamePrefix is environment.namePrefix. QueuePrefix is
// reset.queuePrefix, and an empty value selects every queue of the vhost.
type ResetScope struct {
	NamePrefix  string
	QueuePrefix string
}

// Purges reports whether the reset purges the named queue. The lock queue is
// never in scope: SDD section 4.8 declares it exclusive, so the management API
// refuses the purge while a run holds it, and it holds no test data.
func (s ResetScope) Purges(name string) bool {
	if name == LockQueueName(s.NamePrefix) {
		return false
	}
	if s.QueuePrefix == "" {
		return true
	}
	return strings.HasPrefix(name, s.QueuePrefix) || IsCitadelQueue(s.NamePrefix, name)
}

// IsAppQueue reports whether the named queue is an application queue inside the
// scope. The unconsumed-depth check of SDD section 4.11 reads only these, so it
// reports neither a Citadel-owned queue nor the queue of another environment.
func (s ResetScope) IsAppQueue(name string) bool {
	return s.Purges(name) && !IsCitadelQueue(s.NamePrefix, name)
}
