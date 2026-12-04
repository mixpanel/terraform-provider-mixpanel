package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/mixpanel/terraform-provider-mixpanel/internal/client"
)

type teamPermissionSnapshot struct {
	ID                   int64
	Name                 string
	OrganizationRole     string
	ProjectRoles         map[int64]string
	ClassifiedProjectIDs map[int64]struct{}
}

// readOrganizationTeamPermissions returns only the permission fields required
// by callers. In particular, nested project payloads are never retained.
func readOrganizationTeamPermissions(ctx context.Context, api *client.Client, organizationID int64) (map[int64]teamPermissionSnapshot, error) {
	if organizationID <= 0 {
		return nil, fmt.Errorf("invalid organization identity")
	}
	body, err := api.Do(ctx, "GET", fmt.Sprintf("/organizations/%d/teams", organizationID), nil)
	if err != nil {
		return nil, fmt.Errorf("reading organization team permissions failed")
	}
	// Validate the status envelope directly; the team list response is an array
	// and cannot use helpers that unwrap service-account object responses.
	var root map[string]json.RawMessage
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, fmt.Errorf("invalid team permissions response")
	}
	var status string
	if json.Unmarshal(root["status"], &status) != nil || status != "ok" {
		return nil, fmt.Errorf("invalid team permissions status")
	}
	for _, key := range []string{"next", "next_page", "next_cursor", "cursor", "pagination", "has_more", "page", "page_size", "limit", "offset"} {
		switch string(root[key]) {
		case "", "null", "false", `""`:
		default:
			return nil, fmt.Errorf("unexpected paginated team permissions response (%s)", key)
		}
	}
	var rawTeams []json.RawMessage
	if raw, exists := root["results"]; !exists || string(raw) == "null" || json.Unmarshal(raw, &rawTeams) != nil {
		return nil, fmt.Errorf("invalid team permissions results")
	}
	for _, key := range []string{"total", "total_count", "count"} {
		if raw, exists := root[key]; exists && string(raw) != strconv.Itoa(len(rawTeams)) {
			return nil, fmt.Errorf("incomplete team permissions response (%s)", key)
		}
	}
	result := make(map[int64]teamPermissionSnapshot, len(rawTeams))
	for _, raw := range rawTeams {
		var row map[string]json.RawMessage
		if json.Unmarshal(raw, &row) != nil || row == nil {
			return nil, fmt.Errorf("invalid team permission record")
		}
		id, err := positiveJSONID(row["id"])
		if err != nil {
			return nil, fmt.Errorf("invalid team identity")
		}
		if _, dup := result[id]; dup {
			return nil, fmt.Errorf("duplicate team identity")
		}
		var snap teamPermissionSnapshot
		snap.ID = id
		if json.Unmarshal(row["name"], &snap.Name) != nil || snap.Name == "" {
			return nil, fmt.Errorf("invalid team name")
		}
		if json.Unmarshal(row["orgRole"], &snap.OrganizationRole) != nil || snap.OrganizationRole == "" {
			return nil, fmt.Errorf("invalid team organization role")
		}
		var projects []json.RawMessage
		if raw, exists := row["projects"]; !exists || string(raw) == "null" || json.Unmarshal(raw, &projects) != nil {
			return nil, fmt.Errorf("invalid team project roles")
		}
		snap.ProjectRoles = make(map[int64]string, len(projects))
		for _, p := range projects {
			var fields map[string]json.RawMessage
			if json.Unmarshal(p, &fields) != nil || fields == nil {
				return nil, fmt.Errorf("invalid team project role")
			}
			pid, e := positiveJSONID(fields["id"])
			if e != nil {
				return nil, fmt.Errorf("invalid project identity")
			}
			var role string
			if json.Unmarshal(fields["role"], &role) != nil || role == "" {
				return nil, fmt.Errorf("invalid project role")
			}
			if _, dup := snap.ProjectRoles[pid]; dup {
				return nil, fmt.Errorf("duplicate project role identity")
			}
			snap.ProjectRoles[pid] = role
		}
		var classified []json.RawMessage
		if raw, exists := row["projectsWithSensitiveAccess"]; !exists || string(raw) == "null" || json.Unmarshal(raw, &classified) != nil {
			return nil, fmt.Errorf("invalid classified project IDs")
		}
		snap.ClassifiedProjectIDs = make(map[int64]struct{}, len(classified))
		for _, rawID := range classified {
			pid, e := positiveJSONID(rawID)
			if e != nil {
				return nil, fmt.Errorf("invalid classified project identity")
			}
			if _, dup := snap.ClassifiedProjectIDs[pid]; dup {
				return nil, fmt.Errorf("duplicate classified project identity")
			}
			snap.ClassifiedProjectIDs[pid] = struct{}{}
		}
		result[id] = snap
	}
	return result, nil
}

func positiveJSONID(raw json.RawMessage) (int64, error) {
	token := string(raw)
	if token == "" || token[0] < '0' || token[0] > '9' || strings.ContainsAny(token, ".eE\"+- \\t\\r\\n") {
		return 0, fmt.Errorf("invalid numeric identity")
	}
	id, err := strconv.ParseInt(token, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid numeric identity")
	}
	return id, nil
}
