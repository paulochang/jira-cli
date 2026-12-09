package client

// SetPageSize changes the limit sent with paged Tempo requests and returns a
// func that restores it.
func SetPageSize(n int) func() {
	old := tempoPageSize
	tempoPageSize = n
	return func() { tempoPageSize = old }
}
