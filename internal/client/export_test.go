package client

import "net/http"

// SetPageSize changes the limit sent with paged Tempo requests and returns a
// func that restores it.
func SetPageSize(n int) func() {
	old := tempoPageSize
	tempoPageSize = n
	return func() { tempoPageSize = old }
}

// UploadHTTP exposes the client used by Upload and Download.
func (c *Client) UploadHTTP() *http.Client { return c.uploadClient() }
