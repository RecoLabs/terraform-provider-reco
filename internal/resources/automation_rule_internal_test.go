package resources

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/recolabs/terraform-provider-reco/internal/client"
)

func TestPartialUpdateDetail_timeoutKeepsRecoveryInItsOwnParagraph(t *testing.T) {
	err := &client.RequestTimeoutError{Method: http.MethodPut, Path: "/automation-rules/x/state", Timeout: time.Minute}
	got := partialUpdateDetail(true, false, err)
	if strings.Contains(got, "..") {
		t.Errorf("recovery paragraph was glued onto the sentence: %q", got)
	}
	for _, want := range []string{
		"turning the rule on or off failed",
		"Terraform kept the previous state",
		"Whether Reco saved this change is unknown",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("detail %q does not contain %q", got, want)
		}
	}

	plain := partialUpdateDetail(true, false, errors.New("HTTP 500"))
	if !strings.Contains(plain, "failed: HTTP 500. Terraform kept the previous state") {
		t.Errorf("non-timeout detail = %q", plain)
	}
}
