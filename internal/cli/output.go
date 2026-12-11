package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.leon123858.instagramCLI/internal/graph"
	"github.leon123858.instagramCLI/internal/service"
)

type jsonSuccessEnvelope struct {
	OK   bool `json:"ok"`
	Data any  `json:"data"`
}

type jsonErrorEnvelope struct {
	OK    bool              `json:"ok"`
	Error *service.AppError `json:"error"`
}

func isJSONOutput(flagVal string) bool {
	v := strings.TrimSpace(flagVal)
	if v == "" {
		v = strings.TrimSpace(os.Getenv("IGCLI_OUTPUT"))
	}
	return strings.EqualFold(v, "json")
}

func writeJSONSuccess(w io.Writer, data any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(jsonSuccessEnvelope{
		OK:   true,
		Data: data,
	})
}

func isJSONOutputFromArgs(flagVal string, rawArgs []string) bool {
	if isJSONOutput(flagVal) {
		return true
	}
	for i := 0; i < len(rawArgs); i++ {
		arg := strings.TrimSpace(rawArgs[i])
		if arg == "-o=json" || arg == "--output=json" || strings.EqualFold(arg, "-o=json") || strings.EqualFold(arg, "--output=json") {
			return true
		}
		if (arg == "-o" || arg == "--output") && i+1 < len(rawArgs) && strings.EqualFold(strings.TrimSpace(rawArgs[i+1]), "json") {
			return true
		}
	}
	return false
}

func classifyCLIError(err error) *service.AppError {
	if err == nil {
		return nil
	}
	appErr := service.WrapError(err)
	// Cobra flag / positional argument errors do not come wrapped in *service.AppError or *graph.GraphError;
	// map them to VALIDATION_ERROR (Exit Code 3) rather than API_ERROR.
	if appErr.Code == graph.ErrKindAPI && isCobraUsageError(err.Error()) {
		return &service.AppError{
			Code:    graph.ErrKindValidation,
			Message: err.Error(),
			Cause:   err,
		}
	}
	return appErr
}

func isCobraUsageError(msg string) bool {
	prefixes := []string{
		"unknown flag:",
		"unknown shorthand flag:",
		"unknown command ",
		"accepts ",
		"requires at least ",
		"requires at most ",
		"flag needs an argument:",
		"invalid argument ",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(msg, p) {
			return true
		}
	}
	return false
}

func writeErrorOutput(stdout, stderr io.Writer, outputFlag string, rawArgs []string, err error) int {
	appErr := classifyCLIError(err)
	if appErr == nil {
		return service.ExitOK
	}
	if isJSONOutputFromArgs(outputFlag, rawArgs) {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(jsonErrorEnvelope{
			OK:    false,
			Error: appErr,
		})
	} else {
		_, _ = fmt.Fprintf(stderr, "Error [%s]: %s\n", appErr.Code, appErr.Message)
	}
	return appErr.ExitCode()
}
