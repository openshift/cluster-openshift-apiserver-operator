/*
This command is used to run the Cluster OpenShift API Server Operator tests extension for OpenShift.
It registers the Cluster OpenShift API Server Operator tests with the OpenShift Tests Extension framework
and provides a command-line interface to execute them.
For further information, please refer to the documentation at:
https://github.com/openshift-eng/openshift-tests-extension/blob/main/cmd/example-tests/main.go
*/
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/openshift-eng/openshift-tests-extension/pkg/cmd"
	e "github.com/openshift-eng/openshift-tests-extension/pkg/extension"
	et "github.com/openshift-eng/openshift-tests-extension/pkg/extension/extensiontests"
	g "github.com/openshift-eng/openshift-tests-extension/pkg/ginkgo"

	"github.com/spf13/cobra"
)

func main() {
	registry := e.NewRegistry()
	ext := e.NewExtension("openshift", "payload", "cluster-openshift-apiserver-operator")

	// Suite: operator/parallel (fast, parallel-safe operator tests)
	ext.AddSuite(e.Suite{
		Name: "openshift/cluster-openshift-apiserver-operator/operator/parallel",
		Qualifiers: []string{
			`name.contains("[Operator]") && !name.contains("[Serial]")`,
		},
	})

	// Suite: operator/serial (explicitly serial operator tests)
	ext.AddSuite(e.Suite{
		Name:        "openshift/cluster-openshift-apiserver-operator/operator/serial",
		Parallelism: 1,
		Qualifiers: []string{
			`name.contains("[Operator]") && name.contains("[Serial]")`,
		},
	})

	// Suite: all (includes everything)
	ext.AddSuite(e.Suite{
		Name: "openshift/cluster-openshift-apiserver-operator/all",
	})

	// Suite: encryption-kms (KMS encryption tests, serial execution)
	ext.AddSuite(e.Suite{
		Name:        "openshift/cluster-openshift-apiserver-operator/encryption-kms",
		Parallelism: 1,
		Qualifiers: []string{
			`name.contains("KMSEncryption") && !name.contains("[Suite:encryption-kms-2]") && !name.contains("[Suite:encryption-kms-3]")`,
		},
	})

	// Suite: encryption-kms-2 (KMS to KMS migration tests, serial execution)
	ext.AddSuite(e.Suite{
		Name:        "openshift/cluster-openshift-apiserver-operator/encryption-kms-2",
		Parents:     []string{"openshift/kms"},
		Parallelism: 1,
		Qualifiers: []string{
			`name.contains("[Suite:encryption-kms-2]")`,
		},
	})

	ext.AddSuite(e.Suite{
		Name:        "openshift/cluster-openshift-apiserver-operator/encryption-kms-3",
		Parents:     []string{"openshift/kms"},
		Parallelism: 1,
		Qualifiers: []string{
			`name.contains("[Suite:encryption-kms-3]")`,
		},
	})

	ext.AddSuite(e.Suite{
		Name:        "openshift/cluster-openshift-apiserver-operator/encryption",
		Parallelism: 1,
		Qualifiers: []string{
			`name.contains("[Suite:encryption]")`,
		},
	})

	ext.AddSuite(e.Suite{
		Name:        "openshift/cluster-openshift-apiserver-operator/encryption-rotation",
		Parallelism: 1,
		Qualifiers: []string{
			`name.contains("[Suite:encryption-rotation]")`,
		},
	})

	specs, err := g.BuildExtensionTestSpecsFromOpenShiftGinkgoSuite()
	if err != nil {
		panic(fmt.Sprintf("couldn't build extension test specs from ginkgo: %+v", err.Error()))
	}

	// Ensure [Disruptive] tests are also [Serial]
	specs = specs.Walk(func(spec *et.ExtensionTestSpec) {
		if strings.Contains(spec.Name, "[Disruptive]") && !strings.Contains(spec.Name, "[Serial]") {
			spec.Name = strings.ReplaceAll(
				spec.Name,
				"[Disruptive]",
				"[Serial][Disruptive]",
			)
		}
	})

	// Preserve original-name labels for renamed tests
	specs = specs.Walk(func(spec *et.ExtensionTestSpec) {
		for label := range spec.Labels {
			if strings.HasPrefix(label, "original-name:") {
				parts := strings.SplitN(label, "original-name:", 2)
				if len(parts) > 1 {
					spec.OriginalName = parts[1]
				}
			}
		}
	})

	// Ignore obsolete tests
	ext.IgnoreObsoleteTests(
	// "[sig-openshift-apiserver] <test name here>",
	)

	// Initialize environment before running any tests
	specs.AddBeforeAll(func() {
		// do stuff
	})

	ext.AddSpecs(specs)
	registry.Register(ext)

	root := &cobra.Command{
		Long: "Cluster OpenShift API Server Operator Tests Extension",
	}

	root.AddCommand(cmd.DefaultExtensionCommands(registry)...)

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}
