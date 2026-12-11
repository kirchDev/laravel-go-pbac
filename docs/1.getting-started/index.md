---
title: Getting started
description: What PBAC does in a Laravel for Go application, how to install it and how to make your first check.
icon: lucide:rocket
---

PBAC adds roles and permissions to a [Laravel for Go](https://laravel.com/go/docs) application. You give a role to a user or another model, grant the role an ability such as `posts.update`, and check it with `pbac.Allows(ctx, user, "posts.update", pbac.TargetOf(post))`.

- A role is global or belongs to one context, such as an organisation, team or project. Your application chooses which contexts are active for a check.
- A grant applies to every record or to one record. It can also depend on a [named condition](/guides/limit-a-permission-with-a-condition).
- Stored [access policies](/guides/deny-or-allow-with-policies) can deny or allow before any role grant counts.
- A team can pass a role on to its members through [inheritance](/guides/inherit-roles-through-a-team).
- Every decision carries a reason code and a [trace](/guides/find-out-why-access-was-decided) that shows what decided it.

PBAC writes the same tables as the PHP package [laravel-pbac](https://github.com/kirchDev/laravel-pbac), so a Laravel application and a Laravel for Go service can [share one database](/integration/share-a-database-with-laravel-pbac).

Start with the installation, then make your first check. The complete example shows global, organisation and team roles working together.

To see how PBAC differs from Casbin and from Laravel for Go's own policies, [compare it with other packages](/getting-started/comparison).

::page-cards
::
