package reports

func SetMaxDecompressed(n int64) func() {
	old := maxDecompressed
	maxDecompressed = n
	return func() { maxDecompressed = old }
}
