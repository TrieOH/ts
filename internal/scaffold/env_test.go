package scaffold

import "testing"

func TestAlignEnv(t *testing.T) {
	in := `# header
APP_NAME=Todo             # [required]
PORT=8080 # [optional]
CORS_ALLOWED_HEADERS=Content-Type,X-Request-ID,Authorization,X-API-KEY # [required]
NO_COMMENT=1
BLANK=    # [required]

A=1 # a
LONGER_NAME=value   # b
`
	want := `# header
APP_NAME=Todo # [required]
PORT=8080     # [optional]
CORS_ALLOWED_HEADERS=Content-Type,X-Request-ID,Authorization,X-API-KEY # [required]
NO_COMMENT=1
# [required]
BLANK=

A=1               # a
LONGER_NAME=value # b
`
	if got := alignEnv(in); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
