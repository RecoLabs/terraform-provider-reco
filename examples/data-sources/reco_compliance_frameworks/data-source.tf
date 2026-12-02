data "reco_compliance_frameworks" "all" {}

output "compliance_framework_titles" {
  value = [for f in data.reco_compliance_frameworks.all.compliance_frameworks : f.title]
}
