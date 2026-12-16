package main

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestSpecgen(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "tools/specgen")
}

// find returns the loaded operation with that id, failing the spec if there is none.
func find(ops []operation, id string) operation {
	GinkgoHelper()

	for _, candidate := range ops {
		if candidate.ID == id {
			return candidate
		}
	}
	Fail("the mini spec has no operation " + id)
	return operation{}
}

// paramOf returns an operation's parameter by name and location.
func paramOf(owner operation, in, name string) param {
	GinkgoHelper()

	for _, parameter := range owner.Params {
		if parameter.In == in && parameter.Name == name {
			return parameter
		}
	}
	Fail("operation " + owner.ID + " has no " + in + " parameter " + name)
	return param{}
}
