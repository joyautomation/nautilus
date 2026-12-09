package webapi

// DropCurrentToken forgets the client's token without a Logout, as a
// caller that found it expired does just before it logs in again.
func DropCurrentToken(c *Client) {
	c.mu.Lock()
	c.token = ""
	c.mu.Unlock()
}

// HoldLogin takes the single-flight login slot, as a login in progress
// does, and returns the function that gives it back.
func HoldLogin(c *Client) (release func()) {
	c.loginSem <- struct{}{}
	return func() { <-c.loginSem }
}
