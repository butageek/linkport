package version

// Version is the semantic version of Linkport. Release builds may override it
// via -ldflags "-X github.com/butageek/linkport/internal/version.Version=X.Y.Z".
var Version = "0.6.0"
