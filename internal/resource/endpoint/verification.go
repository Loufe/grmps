package endpoint

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/resource"
)

const VerifyOptionsPath = "/api/trees/{tree_id}/verify"

type VerifySelection struct {
	Severity, Type string
	Rules          []int
	FailOn         string
}

func (o VerifySelection) Validate() error {
	for _, rule := range o.Rules {
		if rule <= 0 {
			return fault.InvalidInput(errors.New("verification rule IDs must be positive"))
		}
	}
	return nil
}

// VerifyTreeOptions selects a tree, the native verifier options, the reported
// findings and how long to observe the verification job.
type VerifyTreeOptions struct {
	Tree      string
	Options   resource.Object
	Selection VerifySelection
	job.NativeOptions
}

// TreeVerification reports a verification job: the tree, the selected findings once the job completes, and the job's report. The findings replace the report's result; a result they cannot be read from leaves the report incomplete.
type TreeVerification struct {
	Tree string `json:"tree"`
	*VerificationFindings
	*job.Report
}

// VerificationFindings is the selected verifier issues, how many there are of
// all the verifier returned, and how many of them are errors and warnings.
type VerificationFindings struct {
	Issues   []resource.Object `json:"issues"`
	Count    int               `json:"count"`
	Total    int               `json:"total"`
	Errors   int               `json:"errors"`
	Warnings int               `json:"warnings"`
}

// VerifyTree dispatches the native verifier once. Any selection or failure
// policy implies waiting, and the selected findings replace the native result.
// It retains the report, even on error, once the verifier was dispatched.
func VerifyTree(ctx context.Context, client *gramps.Client, options VerifyTreeOptions) (*TreeVerification, error) {
	if err := ArtifactID(options.Tree); err != nil {
		return nil, err
	}
	if err := options.Selection.Validate(); err != nil {
		return nil, err
	}
	query, err := resource.EncodeQueryOptions(options.Options)
	if err != nil {
		return nil, err
	}
	if options.Selection.Severity != "" || options.Selection.Type != "" || len(options.Selection.Rules) > 0 || options.Selection.FailOn != "none" {
		options.Wait = true
	}
	operation, err := job.NativeOperation(ctx, client, client.Do, TreePath(options.Tree)+"/verify", query, options.NativeOptions, false)
	if operation == nil {
		return nil, err
	}
	result := &TreeVerification{Tree: options.Tree, Report: operation.Report()}
	if err != nil || !operation.Complete {
		return result, err
	}
	findings, err := verificationFindings(operation.Result, options.Selection)
	if findings == nil {
		result.Complete = false
	} else {
		result.Result, result.VerificationFindings = nil, findings
	}
	return result, err
}

// verificationFindings keeps native messages, rule parameters, record IDs and
// handles. Threshold/rule semantics come from the server rather than reimplementing
// the verifier. Failure policy applies to the selected, fully returned findings.
func verificationFindings(value any, selection VerifySelection) (*VerificationFindings, error) {
	if err := selection.Validate(); err != nil {
		return nil, err
	}
	items, ok := value.([]any)
	if !ok || items == nil {
		return nil, errors.New("verification result must be an issue list")
	}
	issues := []resource.Object{}
	errorsCount, warnings := 0, 0
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, errors.New("verification issue must be an object")
		}
		issue := resource.Object(object)
		severity, kind := issue.Str("severity"), strings.ToLower(issue.Str("object_type"))
		if !slices.Contains([]string{"error", "warning"}, severity) || !slices.Contains([]string{"person", "family"}, kind) || issue.Str("object_handle") == "" || issue.Str("message") == "" {
			return nil, errors.New("verification issue lacks native severity, record identity or message")
		}
		rule, err := strconv.Atoi(issue.Str("rule_id"))
		if err != nil || rule <= 0 {
			return nil, errors.New("verification issue lacks a positive rule ID")
		}
		if selection.Severity != "" && severity != selection.Severity || selection.Type != "" && kind != selection.Type || len(selection.Rules) > 0 && !slices.Contains(selection.Rules, rule) {
			continue
		}
		copy, err := resource.Clone(issue)
		if err != nil {
			return nil, err
		}
		issues = append(issues, copy)
		if severity == "error" {
			errorsCount++
		} else {
			warnings++
		}
	}
	result := &VerificationFindings{Issues: issues, Count: len(issues), Total: len(items), Errors: errorsCount, Warnings: warnings}
	if selection.FailOn == "any" && len(issues) > 0 || selection.FailOn == "error" && errorsCount > 0 || selection.FailOn == "warning" && warnings > 0 {
		return result, fmt.Errorf("tree verification found %d errors and %d warnings matching the selection", errorsCount, warnings)
	}
	return result, nil
}
