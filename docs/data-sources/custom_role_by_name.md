---
page_title: "mixpanel_custom_role_by_name Data Source - mixpanel"
subcategory: "Administration & Access"
description: |-
  Looks up one custom role by exact name in a project.
---

# mixpanel_custom_role_by_name (Data Source)

Looks up a custom role by exact, case-sensitive name in a project. The lookup fails if no role matches or if more than one role has that name.

## Example Usage

```terraform
data "mixpanel_custom_role_by_name" "analyst" {
  project_id = "1234567"
  name       = "Analyst"
}

output "analyst_custom_role_id" {
  value = data.mixpanel_custom_role_by_name.analyst.role_id
}
```

## Schema

### Required

- `project_id` (String) Project containing the custom role.
- `name` (String) Exact, case-sensitive custom role name.

### Read-Only

- `role_id` (String) Mixpanel identifier of the matching custom role.
