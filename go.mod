module github.com/TrieOH/ts

go 1.27.5

require (
	github.com/TrieOH/ts/kit v0.0.0
	golang.org/x/tools v0.54.0
	gopkg.in/yaml.v3 v3.0.1
)

require (
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
)

replace github.com/TrieOH/ts/kit => ./kit

replace github.com/TrieOH/TheTree/sdk/go/IdentityX => ../sdk/go/IdentityX
