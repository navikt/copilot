package main

// cluster is one row of the fixed table. A team picks the row by name and can
// never supply the host, the audience or the /fleet link itself.
type cluster struct {
	host     string
	aud      string
	fleetURL string
	open     bool
}

// fleetURL values: my-copilot's ingresses in apps/my-copilot/.nais/dev-gcp.yaml
// and prod-gcp.yaml, plus the /fleet route.
var clusters = map[string]cluster{
	"dev-gcp": {
		host:     "https://fleet-deploy.ekstern.dev.nav.no",
		aud:      "https://fleet-deploy.ekstern.dev.nav.no",
		fleetURL: "https://ki-utvikling.ekstern.dev.nav.no/fleet",
		open:     true,
	},
	"prod-gcp": {
		host:     "https://fleet-deploy.nav.no",
		aud:      "https://fleet-deploy.nav.no",
		fleetURL: "https://ki-utvikling.nav.no/fleet",
		open:     false,
	},
}

const applySetPath = "/apis/fleet.nav.no/v1alpha1/applysets"
