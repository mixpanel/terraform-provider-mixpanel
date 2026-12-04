---
page_title: "mixpanel_team_data_view Resource - mixpanel"
subcategory: "Administration & Access"
description: |-
  Grants an existing Mixpanel team access to a Data View.
---

# mixpanel_team_data_view (Resource)

Manages one team's membership in a Mixpanel Data View. The team must have
access to the parent project through a project role. Members inherit the
Data View grant through the team.

## Example Usage

The project and team must already exist, and the team must have access to the
parent project.

```terraform
resource "mixpanel_team_data_view" "analytics" {
  project_id   = 1234567
  workspace_id = 2345678
  team_id      = 3456789
}
```

## Schema

### Required

- `project_id` (Number) The parent Mixpanel project ID.
- `workspace_id` (Number) The ID of the Data View in that project.
- `team_id` (Number) The ID of the team receiving access.

### Read-only

- `id` (String) The composite membership ID in the form `project_id:workspace_id:team_id`.

## Import

Import an existing grant using the composite ID.

```terraform
import {
  to = mixpanel_team_data_view.analytics
  id = "1234567:2345678:3456789"
}
```

Removing the resource revokes the selected team's Data View membership.
Individual memberships and grants to other teams are managed independently.
