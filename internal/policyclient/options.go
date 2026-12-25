package policyclient

import "time"

type Option func(*Client)

func WithAttemptTimeout(timeout time.Duration) Option {
	return func(c *Client) { c.attemptTimeout = timeout }
}

func WithoutEscalation() Option {
	return func(c *Client) { c.escalationUnserved = true }
}
