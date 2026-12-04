// Hand-written permission refresh shared by native service accounts and grants.
package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"sort"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/mixpanel/terraform-provider-mixpanel/internal/client"
)

// Decode only complete, successful responses. Pagination cannot establish
// absence: fail until the API's pagination contract is implemented explicitly.
func serviceAccountResponse(body []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, fmt.Errorf("invalid permission response JSON")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("unexpected trailing permission response JSON")
	}
	if env, ok := value.(map[string]any); ok {
		if status, exists := env["status"]; exists && status != "ok" {
			return nil, fmt.Errorf("permission response status is not ok")
		}
		for _, key := range []string{"next", "next_page", "next_cursor", "cursor", "pagination", "has_more", "page", "page_size", "limit", "offset"} {
			if v, exists := env[key]; exists && v != nil && v != false && v != "" {
				return nil, fmt.Errorf("paginated permission response is unsupported (%s)", key)
			}
		}
		if results, exists := env["results"]; exists {
			if _, ok := env["status"]; !ok {
				return nil, fmt.Errorf("permission results envelope is missing status")
			}
			for _, key := range []string{"total", "total_count", "count"} {
				if total, exists := env[key]; exists {
					rows, ok := results.([]any)
					n, nok := total.(json.Number)
					if !ok || !nok || string(n) != fmt.Sprint(len(rows)) {
						return nil, fmt.Errorf("incomplete permission response (%s)", key)
					}
				}
			}
			return results, nil
		}
	}
	return value, nil
}

func permissionID(value any) (int64, error) {
	n, ok := value.(json.Number)
	if !ok {
		return 0, fmt.Errorf("expected a numeric permission identity")
	}
	return serviceAccountProjectID(string(n))
}

func permissionRows(value any) ([]map[string]any, error) {
	rows, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("expected a permissions array")
	}
	result := make([]map[string]any, 0, len(rows))
	seen := map[int64]bool{}
	for _, row := range rows {
		m, ok := row.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected a permission row object")
		}
		id, err := permissionID(m["id"])
		if err != nil {
			return nil, err
		}
		if seen[id] {
			return nil, fmt.Errorf("duplicate permission identity %d", id)
		}
		seen[id] = true
		result = append(result, m)
	}
	return result, nil
}

func permissionRole(value any) (string, error) {
	role, ok := value.(string)
	if !ok || role == "" {
		return "", fmt.Errorf("missing or malformed permission role")
	}
	return role, nil
}

func echoedServiceAccountProjects(value any) ([]any, error) {
	rows, err := permissionRows(value)
	if err != nil {
		return nil, err
	}
	sort.Slice(rows, func(i, j int) bool {
		a, _ := permissionID(rows[i]["id"])
		b, _ := permissionID(rows[j]["id"])
		return a < b
	})
	grants := make([]any, 0, len(rows))
	for _, row := range rows {
		role, err := permissionRole(row["role"])
		if err != nil {
			return nil, err
		}
		grants = append(grants, map[string]any{"id": row["id"], "role": role})
	}
	return grants, nil
}

func readPermissionRows(ctx context.Context, c *client.Client, path string) ([]map[string]any, error) {
	body, err := c.Do(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	value, err := serviceAccountResponse(body)
	if err != nil {
		return nil, err
	}
	return permissionRows(value)
}

func findServiceAccount(rows []map[string]any, accountID int64) (map[string]any, bool) {
	for _, row := range rows {
		id, _ := permissionID(row["id"])
		if id == accountID {
			return row, true
		}
	}
	return nil, false
}

// Only numeric service-account.user -> project.users.id establishes a grant.
// Names and emails are deliberately never used for identity matching.
func joinedServiceAccountProjects(ctx context.Context, c *client.Client, org string, account map[string]any) ([]any, error) {
	userID, err := permissionID(account["user"])
	if err != nil {
		return nil, fmt.Errorf("invalid service-account user identity: %w", err)
	}
	projects, err := readPermissionRows(ctx, c, "/organizations/"+org+"/projects/")
	if err != nil {
		return nil, err
	}
	grants := make([]any, 0)
	for _, project := range projects {
		users, err := permissionRows(project["users"])
		if err != nil {
			return nil, fmt.Errorf("invalid project users: %w", err)
		}
		for _, user := range users {
			role, err := permissionRole(user["role"])
			if err != nil {
				return nil, err
			}
			id, _ := permissionID(user["id"])
			if id == userID {
				grants = append(grants, map[string]any{"id": project["id"], "role": role})
			}
		}
	}
	return echoedServiceAccountProjects(grants)
}

func enrichServiceAccountPermissions(ctx context.Context, c *client.Client, org, rawID string, wire map[string]any) error {
	accountID, err := serviceAccountProjectID(rawID)
	if err != nil {
		return err
	}
	actualID, err := permissionID(wire["id"])
	if err != nil || actualID != accountID {
		return fmt.Errorf("service-account detail identity does not match requested account")
	}
	role, roleErr := permissionRole(wire["role"])
	projects, projectsErr := echoedServiceAccountProjects(wire["projects"])
	if roleErr == nil && projectsErr == nil {
		wire["role"], wire["projects"] = role, projects
		return nil
	}
	rows, err := readPermissionRows(ctx, c, "/api/app/organizations/"+org+"/service-accounts")
	if err != nil {
		return err
	}
	account, found := findServiceAccount(rows, accountID)
	if !found {
		return fmt.Errorf("service account missing from organization permissions response")
	}
	if user, exists := wire["user"]; exists {
		userID, userErr := permissionID(user)
		listedUserID, listedErr := permissionID(account["user"])
		if userErr != nil || listedErr != nil || userID != listedUserID {
			return fmt.Errorf("service-account user identity differs between detail and organization list")
		}
	}
	if roleErr != nil {
		role, err = permissionRole(account["org_role"])
		if err != nil {
			return err
		}
	}
	if projectsErr != nil {
		projects, err = echoedServiceAccountProjects(account["projects"])
		if err != nil {
			projects, err = joinedServiceAccountProjects(ctx, c, org, account)
		}
		if err != nil {
			return err
		}
	}
	// Commit both fields together only after every required lookup succeeded.
	wire["role"], wire["projects"] = role, projects
	return nil
}

func readServiceAccountProjectRole(ctx context.Context, c *client.Client, org string, accountID, projectID int64) (string, bool, error) {
	rows, err := readPermissionRows(ctx, c, "/api/app/organizations/"+org+"/service-accounts")
	if err != nil {
		return "", false, err
	}
	account, found := findServiceAccount(rows, accountID)
	if !found {
		return "", false, nil
	}
	projects, err := echoedServiceAccountProjects(account["projects"])
	if err != nil {
		projects, err = joinedServiceAccountProjects(ctx, c, org, account)
	}
	if err != nil {
		return "", false, err
	}
	for _, grant := range projects {
		row := grant.(map[string]any)
		id, _ := permissionID(row["id"])
		if id == projectID {
			return row["role"].(string), true, nil
		}
	}
	return "", false, nil
}

// Keep the order of surviving configured grants. projects is a List that forces
// replacement: sorting existing entries on refresh would replace credentials
// even when membership and roles did not change. New grants use numeric order.
func preserveServiceAccountProjectOrder(prior tftypes.Value, actual any) ([]any, error) {
	canonical, err := echoedServiceAccountProjects(actual)
	if err != nil {
		return nil, err
	}
	if prior.IsNull() || !prior.IsKnown() {
		return canonical, nil
	}
	var root map[string]tftypes.Value
	if err := prior.As(&root); err != nil {
		return nil, fmt.Errorf("invalid prior service-account state")
	}
	projects, exists := root["projects"]
	if !exists {
		return nil, fmt.Errorf("prior service-account state is missing projects")
	}
	if projects.IsNull() || !projects.IsKnown() {
		return canonical, nil
	}
	if !projects.Type().Is(tftypes.List{}) {
		return nil, fmt.Errorf("prior service-account projects must be a list")
	}
	var rows []tftypes.Value
	if err := projects.As(&rows); err != nil {
		return nil, fmt.Errorf("invalid prior service-account projects list")
	}
	current := make(map[int64]any, len(canonical))
	for _, grant := range canonical {
		row := grant.(map[string]any)
		id, _ := permissionID(row["id"])
		current[id] = grant
	}
	seen := make(map[int64]bool, len(rows))
	ordered := make([]any, 0, len(canonical))
	for _, row := range rows {
		if row.IsNull() || !row.IsKnown() {
			return nil, fmt.Errorf("unknown or null prior project entry")
		}
		var fields map[string]tftypes.Value
		if err := row.As(&fields); err != nil {
			return nil, fmt.Errorf("invalid prior project entry")
		}
		value, exists := fields["id"]
		if !exists || value.IsNull() || !value.IsKnown() || !value.Type().Is(tftypes.Number) {
			return nil, fmt.Errorf("invalid prior project identity")
		}
		var number big.Float
		if err := value.As(&number); err != nil {
			return nil, fmt.Errorf("invalid prior project identity")
		}
		id, accuracy := number.Int64()
		if accuracy != big.Exact || id <= 0 {
			return nil, fmt.Errorf("prior project identity must be a positive exact int64")
		}
		if seen[id] {
			return nil, fmt.Errorf("duplicate prior project identity %d", id)
		}
		seen[id] = true
		if grant, exists := current[id]; exists {
			ordered = append(ordered, grant)
			delete(current, id)
		}
	}
	for _, grant := range canonical {
		row := grant.(map[string]any)
		id, _ := permissionID(row["id"])
		if _, exists := current[id]; exists {
			ordered = append(ordered, grant)
		}
	}
	return ordered, nil
}
