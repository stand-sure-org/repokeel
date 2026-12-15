package ghclient

import (
	"context"
	"fmt"
)

// CodeSecurityConfigAttachment mirrors GET /repos/{org}/{repo}/code-security-configuration.
type CodeSecurityConfigAttachment struct {
	Status        string `json:"status"` // "attached", "enforced", etc.
	Configuration *struct {
		ID                             int    `json:"id"`
		Name                           string `json:"name"`
		SecretScanning                 string `json:"secret_scanning"`
		SecretScanningPushProtection   string `json:"secret_scanning_push_protection"`
		DependabotAlerts               string `json:"dependabot_alerts"`
		DependabotSecurityUpdates      string `json:"dependabot_security_updates"`
		CodeScanningDelegatedDismissal bool   `json:"code_scanning_delegated_alert_dismissal"`
	} `json:"configuration,omitempty"`
}

// GetCodeSecurityConfig fetches the attached org code security configuration, if any.
// Returns (nil, nil) if none is attached (404).
func (c *Client) GetCodeSecurityConfig(ctx context.Context, org, repo string) (*CodeSecurityConfigAttachment, error) {
	if err := ValidateIdent("org", org); err != nil {
		return nil, err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return nil, err
	}
	var out CodeSecurityConfigAttachment
	err := c.apiJSON(ctx, "GET", fmt.Sprintf("repos/%s/%s/code-security-configuration", org, repo), nil, &out)
	if err != nil {
		if IsStatus(err, 404) {
			return nil, nil
		}
		return nil, err
	}
	return &out, nil
}

// VulnerabilityAlertsState represents whether Dependabot alerts are enabled, disabled, or unavailable.
type VulnerabilityAlertsState string

const (
	AlertsEnabled     VulnerabilityAlertsState = "enabled"
	AlertsDisabled    VulnerabilityAlertsState = "disabled"
	AlertsUnavailable VulnerabilityAlertsState = "unavailable"
)

// GetVulnerabilityAlerts checks GET /repos/{org}/{repo}/vulnerability-alerts (204=enabled, 404=disabled).
func (c *Client) GetVulnerabilityAlerts(ctx context.Context, org, repo string) (VulnerabilityAlertsState, error) {
	if err := ValidateIdent("org", org); err != nil {
		return AlertsUnavailable, err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return AlertsUnavailable, err
	}
	err := c.apiJSON(ctx, "GET", fmt.Sprintf("repos/%s/%s/vulnerability-alerts", org, repo), nil, nil)
	if err == nil {
		return AlertsEnabled, nil
	}
	if IsStatus(err, 404) {
		return AlertsDisabled, nil
	}
	if IsStatus(err, 403) {
		return AlertsUnavailable, nil
	}
	return AlertsUnavailable, err
}

// EnableVulnerabilityAlerts sends PUT /repos/{org}/{repo}/vulnerability-alerts.
func (c *Client) EnableVulnerabilityAlerts(ctx context.Context, org, repo string) error {
	if err := ValidateIdent("org", org); err != nil {
		return err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return err
	}
	return c.apiJSON(ctx, "PUT", fmt.Sprintf("repos/%s/%s/vulnerability-alerts", org, repo), nil, nil)
}

// EnableAutomatedSecurityFixes sends PUT /repos/{org}/{repo}/automated-security-fixes.
func (c *Client) EnableAutomatedSecurityFixes(ctx context.Context, org, repo string) error {
	if err := ValidateIdent("org", org); err != nil {
		return err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return err
	}
	return c.apiJSON(ctx, "PUT", fmt.Sprintf("repos/%s/%s/automated-security-fixes", org, repo), nil, nil)
}
