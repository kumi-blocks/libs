package auth

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestTheReasonOfADenialAndTheTenantCitedAreRecorded(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	verifier := newTestVerifier(t, NewStaticKeySet(signer.toJWK()))
	contract := []byte(`
paths:
  /tenants/{tenant_id}:
    delete:
      operationId: closeTenant
      security: [{bearerAuth: [app:tenants:close]}]
  /things/{thing_id}:
    delete:
      operationId: deleteThing
      security: [{bearerAuth: [app:things:write]}]
x-kumi-scopes:
  scopes:
    - {name: "app:tenants:close", callers: [operator], tenant: customers, marks: [fresh_mfa]}
    - {name: "app:things:write", callers: [person, app], tenant: own}
`)
	const customer = "01990000-0000-7000-8000-0000000000aa"
	for name, tc := range map[string]struct {
		path, caller, scope string
		amr                 []string
		status              int
		denial              DenialReason
		target              string
	}{
		"caller":        {"/tenants/" + customer, "service:kanri", "app:tenants:close", nil, http.StatusForbidden, DeniedCaller, customer},
		"no caller":     {"/tenants/" + customer, "", "app:tenants:close", nil, http.StatusUnauthorized, DeniedCaller, customer},
		"scope":         {"/tenants/" + customer, "operator", "app:tenants:read", []string{"mfa"}, http.StatusForbidden, DeniedScope, customer},
		"second factor": {"/tenants/" + customer, "operator", "app:tenants:close", []string{"pwd"}, http.StatusUnauthorized, DeniedSecondFactor, customer},
		"none":          {"/tenants/" + customer, "operator", "app:tenants:close", []string{"pwd", "mfa"}, http.StatusNoContent, "", customer},
		"own tenant":    {"/things/1", "service:kanri", "app:things:write", nil, http.StatusForbidden, DeniedCaller, ""},
	} {
		t.Run(name, func(t *testing.T) {
			recorder := &fakeAccessRecorder{}
			spec := defaultSpec()
			spec.caller, spec.scope, spec.amr, spec.authTime = tc.caller, tc.scope, tc.amr, new(testNow.Add(-time.Minute))
			rec := send(newContractServer(t, verifier, contract, InstallationSaaS, recorder), dpopRequest{method: http.MethodDelete, path: tc.path, authorization: "Bearer " + signer.sign(t, spec)})
			if rec.Code != tc.status || len(recorder.accesses) != 1 {
				t.Fatalf("status = %d, accesses = %+v", rec.Code, recorder.accesses)
			}
			if a := recorder.accesses[0]; a.Denial != tc.denial || a.TargetTenant != tc.target || string(a.Claims.Caller) != tc.caller {
				t.Fatalf("access = %+v", a)
			}
		})
	}
	if ReadDenialReason(errors.New("other")) != "" || ReadDenialReason(nil) != "" {
		t.Error("only a refusal of the policy has a reason")
	}
}

func TestDenialsAreCountedByReasonAndKindOfCaller(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	policy, err := NewRoutePolicyFromOpenAPI(buildContract(Scope{Name: "app:things:write", Callers: []Caller{CallerPerson}, Tenant: ReachOwn}), "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	for _, claims := range []Claims{{Caller: "service:kanri"}, {Caller: "service:nagare"}, {Caller: CallerPerson}, {Caller: CallerPerson, Scopes: []string{"app:things:write"}}} {
		_ = policy.Authorize(WithClaims(t.Context(), claims), "PUT /scopes/0")
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "kumi.auth.denials" {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				reason, _ := point.Attributes.Value("kumi.denial.reason")
				caller, _ := point.Attributes.Value("kumi.caller")
				counts[reason.AsString()+" "+caller.AsString()] += point.Value
			}
		}
	}
	if counts["caller service"] != 2 || counts["scope person"] != 1 {
		t.Fatalf("counts = %v", counts)
	}
}
