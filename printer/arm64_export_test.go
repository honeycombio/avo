package printer

// ARM64WritesNZCVForTest exposes the flag-effect classification to tests.
func ARM64WritesNZCVForTest(mnemonic string) (writes, known bool) {
	w, k := arm64WritesNZCV[mnemonic]
	return w, k
}

// ARM64RefusesLabelForTest reports whether checkLabel refuses a label.
func ARM64RefusesLabelForTest(name string) (refused bool) {
	defer func() { refused = recover() != nil }()
	checkLabel(name)
	return false
}
