---
page_title: "mixpanel_team_project_role Resource - mixpanel"
subcategory: "Administration & Access"
description: |-
  Manages one built-in or custom project role for an existing Mixpanel team.
---

# mixpanel_team_project_role (Resource)

Manages one project role for an existing organization team. The role can be a built-in value (`admin`, `analyst`, or `consumer`) or the exact display name of a custom role in that project. Custom role names are checked against the project’s custom-role list before a write. Changing between role names updates the same team-project grant.

Team membership, organization roles, and the separate legacy classified-access flag are outside this resource's scope. The resource refuses to write over a grant that already exists when creating it and refuses changes when the team has that separate legacy flag on the project. The guard checks that flag only; it does not inspect permissions configured on a custom role, which may include classified-data access.

## Example Usage

```terraform
resource "mixpanel_custom_role" "reader" {
  project_id  = 1234567
  name        = "UAT Insights Reader"
  description = "Read access for UAT reporting"
  permissions = ["view_base_reports"]
}

resource "mixpanel_team_project_role" "analysts" {
  organization_id = 7654321
  team_id         = 42
  project_id      = 1234567
  role            = mixpanel_custom_role.reader.name
}
```

## Schema

### Required

- `organization_id` (Number) Organization containing the team.
- `team_id` (Number) Existing team to grant access to.
- `project_id` (Number) Project to grant access to.
- `role` (String) Built-in role name or exact, case-sensitive custom role display name.

### Read-Only

- `id` (String) Composite identity `<organization_id>:<team_id>:<project_id>`.

## Import

Import an existing grant with `ORGANIZATION_ID:TEAM_ID:PROJECT_ID`:

```terraform
import {
  to = mixpanel_team_project_role.analysts
  id = "7654321:42:1234567"
}
```
