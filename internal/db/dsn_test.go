package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDirectDSN(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{"neon pooled", "postgresql://u:p@ep-cool-sun-a1b2c3-pooler.ap-southeast-1.aws.neon.tech/db?sslmode=require&channel_binding=require",
			"postgresql://u:p@ep-cool-sun-a1b2c3.ap-southeast-1.aws.neon.tech/db?sslmode=require&channel_binding=require"},
		{"neon pooled, key=value form", "host=ep-cool-sun-a1b2c3-pooler.c-2.eu-central-1.aws.neon.tech user=u dbname=db",
			"host=ep-cool-sun-a1b2c3.c-2.eu-central-1.aws.neon.tech user=u dbname=db"},
		{"neon direct", "postgresql://u:p@ep-cool-sun-a1b2c3.ap-southeast-1.aws.neon.tech/db", ""},
		{"another host", "postgres://u:p@db-pooler.example.org/db", ""},
		{"-pooler in the password", "postgres://u:ep-x-pooler.neon.tech@localhost/db", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := DirectDSN(tc.in)
			if tc.want == "" {
				assert.Equal(t, tc.in, got)
				assert.False(t, changed)
				return
			}
			assert.Equal(t, tc.want, got)
			assert.True(t, changed)
		})
	}
}
