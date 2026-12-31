# Use Isotope

For people who need a Postgres database. Everything here is in the console, and an
[agent](agents.md) can do nearly all of it for you.

You need a role in a project. Your role comes from your groups in Catalyst; an owner of the project
can tell you which. Viewers look, members create databases and look after those, and owners look
after all.

## Create a database

**Create database** asks for seven things: project, name, flavor, size, storage, shape and Postgres
version. It shows what is left of the project's quota.

- **Flavor.** Vector is Standard with the `vector` extension and memory settings for it. You can add
  the extension to a Standard database later.
- **Shape.** Single is one instance. Highly available has a second one on another node that takes
  over when the first fails. You can change it later.
- **Storage** can grow at any time and never shrinks. It can also grow by itself, up to a limit you
  set.

It is ready in a minute or two. Backups are on from the start, and cannot be turned off.

## Connect

**An application in the cluster.** On the **Connect** page, issue a credential for the namespace
that the application runs in. Isotope writes a Secret there with host, port, database, user,
password, connection string and certificate. Point the application at that Secret. If the namespace
is not in the list, a platform administrator has to admit it.

- Each application gets its own credential, which can read, read and write, or own the tables.
- Use the **pooled** address unless you need a session of your own, as migrations do.
- Only namespaces with a credential get through to the database.

**You, to look at the data.** The **SQL** page needs no setup. It shows the tables and runs one
statement at a time. It only reads until you allow changes. Everything that is run there is
recorded.

**You, with a desktop tool.** Switch on access from outside on the **Connect** page. One click
allows the address that you have now. Then get a connection string: it is shown once, works for you
alone, and ends after some hours. If the page does not offer this, the installation has not been set
up for it.

**Rotate** gives a credential a new password; the application uses it after its next start.
**Revoke** ends it at once, with the sessions that are open. Tables that it made stay.

## Change it

| To change | Page | What happens |
|---|---|---|
| Size | Settings | A restart. A highly available database switches over instead, within seconds. |
| Storage | Settings | Nothing stops. |
| Shape, read replicas | Settings | Nothing stops. |
| Extensions, parameters | Extensions, Parameters | Some restart the database. The page says so before you confirm. |
| Stop and start | The button at the top | A stopped database keeps its data, addresses and credentials, and counts with its storage only. Nothing starts it but you. |

Every change is in the database's **History**, with who asked for it.

## Back up and restore

Every database is backed up daily, and its changes are archived all the time. You can restore to any
moment in the last 7 days, or as many as **Settings** says. A **named backup** is one that you take
yourself, and it is kept until somebody deletes it.

**Restoring always makes a new database** and leaves the one it is made from as it is. On the
**Backups** page, choose a moment, a named backup, or the latest state for a copy. The new database
has none of the old one's credentials, so issue new ones and point your application at them. It
counts in the quota.

## Delete it

You type the name to confirm. Applications lose the database at once. Its last changes are backed up
first, and until its backups expire you can restore it from the project's page. Its name is free
again after that.

While **deletion protection** is on, a delete is refused. Whoever manages the database can switch it
off under **Settings**. It is on from the start for highly available databases. Switch it on for any
single database that matters.

**Nobody approves any of this first.** Version 1 has no approvals: what your role allows happens at
once, also when an agent asks. The audit trail, deletion protection and restoring after a delete
[stand in for them](administer.md#no-approvals-in-version-1).

## Upgrades

**Minor versions** come by themselves, in the hour of the week that is the database's maintenance
window. The **Upgrades** page says when, and lets you apply one now or put it off for some weeks.

**Major versions** come only when you ask, and the database does not serve while one runs: about a
minute for a small database. The **Upgrades** page takes you through it:

1. **Check** looks for what stands in the way, and changes nothing.
2. **Rehearse** upgrades a copy, and says how long that did not serve.
3. **Upgrade** backs the database up first. If it fails, the database runs the version it had.

Once you confirm, a screen shows each part of the upgrade as it happens, and whether the database is
online. You can leave it: **Upgrades** and **History** lead back to it, also when the upgrade is over.

There is no way back in place after it has succeeded. The database as it was can be restored as a
new one until those backups expire, without what was written since. Extensions keep the SQL version
that they had.

## When something is wrong

The database's **Overview** says what is wrong in words. **Metrics**, **Queries** and **Logs** show
what it is doing. A refusal says what was asked for and what would be accepted.
