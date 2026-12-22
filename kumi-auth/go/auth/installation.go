package auth

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Installation is what KUMI_INSTALLATION says: the SaaS that Kumi operates, or the installation of one customer.
type Installation string

const (
	InstallationSaaS Installation = "saas"
	InstallationBYOC Installation = "byoc"
)

func (i *Installation) UnmarshalText(b []byte) error {
	switch parsed := Installation(b); parsed {
	case InstallationSaaS, InstallationBYOC, "":
		*i = parsed
		return nil
	}
	return fmt.Errorf("KUMI_INSTALLATION is %q, want %s or %s", b, InstallationSaaS, InstallationBYOC)
}

// CheckServices refuses an installation that contradicts the services configured to call it: each one must be in the
// callers of a scope this installation serves. The scopes that act on customers do not exist in byoc, so a service that
// only calls those, such as the Kanri, stops the startup there.
func CheckServices(installation Installation, configured []string, scopes []Scope) error {
	var problems []error
	for _, name := range configured {
		caller, err := BuildServiceCaller(name)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		if !slices.ContainsFunc(scopes, func(s Scope) bool { return s.IsServed(installation) && slices.Contains(s.Callers, caller) }) {
			problems = append(problems, fmt.Errorf("auth: %s is configured, but no scope served with KUMI_INSTALLATION=%s takes it: "+
				"take it out of the list of services or fix KUMI_INSTALLATION", caller, installation))
		}
	}
	return errors.Join(problems...)
}

func checkInstallation(installation Installation, scopes []Scope) error {
	switch installation {
	case InstallationSaaS, InstallationBYOC:
		return nil
	case "":
	default:
		return fmt.Errorf("KUMI_INSTALLATION is %q, want %s or %s", installation, InstallationSaaS, InstallationBYOC)
	}
	var customers []string
	for _, scope := range scopes {
		if scope.Tenant == ReachCustomers {
			customers = append(customers, string(scope.Name))
		}
	}
	if len(customers) == 0 {
		return nil
	}
	return fmt.Errorf("the scopes %s act on customers: set KUMI_INSTALLATION to %s or %s and build the policy with NewInstallationPolicyFromOpenAPI",
		strings.Join(customers, ", "), InstallationSaaS, InstallationBYOC)
}
