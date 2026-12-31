# Connect an agent

An agent works with Isotope through its MCP server, at the address of the console with `/mcp` after
it. It can do what you can do and never more, and you can give it less.

## Give it access

On the **Agents** page of the console:

1. Create an access token. Choose the project it is for, or one database, whether it may only read,
   and when it ends. A name such as the agent's helps later, because it is in the audit trail.
2. Choose your client: Claude Code, Cursor or VS Code. The page shows the settings to paste, and the
   file they go into. Any other client needs the address, and the token as a bearer token.

The token is shown once. Keep the file with it out of version control. You can revoke it on the same
page, which ends it at once.

## What an agent can do

Everything that you can do in the console with the databases of the token's project. Asked for a
database for an application, it creates one, issues a credential into the application's namespace,
and tells the application's configuration the name of the Secret.

<!-- tools -->
| | Tools |
|---|---|
| Look | `list_projects` `list_databases` `describe_database` `list_catalog` `list_namespaces` `preview_change` |
| Create and change | `create_database` `resize_database` `update_database` `set_extensions` `set_parameters` `stop_database` `start_database` `delete_database` |
| Credentials | `issue_credential` `rotate_credential` `revoke_credential` `list_credentials` |
| Data | `describe_schema` `run_sql` `run_sql_write` `list_statements` |
| Backups | `create_backup` `list_backups` `delete_backup` `restore_database` `clone_database` `list_restores` `list_deleted_databases` |
| Upgrades | `list_pending_upgrades` `defer_upgrade` `apply_upgrade` `check_upgrade` `rehearse_upgrade` `upgrade_database` `list_upgrade_checks` `set_project_window` |
| How it runs | `get_metrics` `get_top_queries` `get_logs` `get_operation` `list_operations` `list_audit` |
<!-- end of tools -->

What takes a while answers at once with an operation. The agent follows it with `get_operation`.

## What an agent cannot do

- **See the password of a database.** No tool returns one, or a connection string that has one. The
  agent gets the name of the Secret, and the application reads it.
- **Get a credential for a person**, become a superuser, or manage access tokens.
- **Do what is for platform administrators**: object stores, the catalog, sizes, quotas, projects
  and admitting namespaces. This holds also when an administrator's agent asks.
- **Change who has which role** in a project.

## Nobody is asked first

Version 1 has no approvals. **If your role allows it, an agent that acts for you can delete a
database at once**, open it to outside addresses, or start a major upgrade. Isotope does not ask
you, although your agent's own client may.

What stands in for approvals is that every action is recorded with your name and the agent's, that
deletion protection refuses a delete while it is on, and that a deleted database can be restored
until its backups expire. An agent that acts for an owner can switch the protection off, so for
databases that matter:

- Give the agent a token for **reading only**, or for one other database.
- Keep its token short. One that has ended does nothing.
- Look at the project's **audit trail**, which has what it did and what it was refused.

`run_sql` cannot change anything. `run_sql_write` can, for whoever manages the database and the
members they allow on its **Settings** page. What a query returns is data that somebody wrote, and
an agent can mistake it for an instruction. This is one more reason to let it only read where that
is enough.
