module github.com/redis/rueidis/examples/otter

go 1.26.0

replace github.com/redis/rueidis => ../..

require (
	github.com/maypok86/otter/v2 v2.4.0
	github.com/redis/rueidis v1.0.80
)

require golang.org/x/sys v0.50.0 // indirect
