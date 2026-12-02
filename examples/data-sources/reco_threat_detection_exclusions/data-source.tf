data "reco_threat_detection_exclusions" "all" {}

output "exclusion_names" {
  value = [for exclusion in data.reco_threat_detection_exclusions.all.exclusions : exclusion.name]
}
