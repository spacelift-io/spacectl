package stack

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTargetArg(t *testing.T) {
	tests := map[string]struct {
		target string
		want   string
	}{
		"plain address":    {`module.network.aws_vpc.this[0]`, `-target=module.network.aws_vpc.this[0]`},
		"for_each key":     {`aws_instance.web["prod"]`, `-target='aws_instance.web["prod"]'`},
		"key with a space": {`aws_instance.web["us east"]`, `-target='aws_instance.web["us east"]'`},
		"key with a quote": {`aws_instance.web["o'brien"]`, `-target='aws_instance.web["o'\''brien"]'`},
		"already quoted":   {`'aws_instance.web["prod"]'`, `-target='aws_instance.web["prod"]'`},
		"already escaped":  {`aws_instance.web[\"prod\"]`, `-target=aws_instance.web[\"prod\"]`},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, test.want, targetArg(test.target))
		})
	}
}
