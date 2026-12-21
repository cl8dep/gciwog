package reports

func SetMaxDecompressed(n int64) func() {
	old := maxDecompressed.Swap(n)
	return func() { maxDecompressed.Store(old) }
}
