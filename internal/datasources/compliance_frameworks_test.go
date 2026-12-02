package datasources_test

import (
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/recolabs/terraform-provider-reco/internal/datasources"
)

func TestComplianceFrameworksRead_unconfiguredClient(t *testing.T) {
	d := datasources.NewComplianceFrameworksDataSource()
	var resp datasource.ReadResponse
	d.Read(t.Context(), datasource.ReadRequest{}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected a diagnostic when the client is not configured")
	}
	if got := resp.Diagnostics[0].Summary(); got != "Missing API credentials" {
		t.Fatalf("summary = %q, want %q", got, "Missing API credentials")
	}
}

func TestAccComplianceFrameworks_read(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("TF_ACC not set; skipping acceptance test")
	}
	testAccPreCheckDS(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactoriesDS(),
		Steps: []resource.TestStep{
			{
				Config: "provider \"reco\" {}\ndata \"reco_compliance_frameworks\" \"all\" {}",
				Check:  resource.TestCheckResourceAttrSet("data.reco_compliance_frameworks.all", "compliance_frameworks.#"),
			},
		},
	})
}
