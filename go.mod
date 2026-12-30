module github.com/splittingatom/isotope

go 1.27.0

require (
	github.com/google/licensecheck v0.3.1
	github.com/minio/pkg/v3 v3.11.0
)

// The console is not Go; some npm packages carry Go files.
ignore ./console
