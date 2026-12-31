# Administer Isotope

For platform administrators: the people in the Catalyst group **Isotope Administrators**, and nobody
else. Everything here is in the console.

## First-run setup

After the installation, the console takes the first administrator through what has to be there
before anybody can create a database:

1. **Register an object store.** Give its address, bucket and keys. Isotope writes, reads and
   deletes a small file to test it, and keeps the keys in a Kubernetes Secret. It shows them to
   nobody.
2. **Give a project its object store.** A new installation has the project `default`. The Catalyst
   groups Isotope Owners, Isotope Members and Isotope Viewers have their roles in it.
3. **Check what databases are made of.** Isotope comes with Postgres versions, three sizes and a
   quota.
4. **Admit namespaces.** An application gets its password in its own namespace, once you admit that.
   This can wait until there is an application.

You can change all of it later under **Administration**.

## Object stores

[These object stores are tested](../object-stores.md) with backup, restore to a point in time, and
expiry. Another one that speaks S3 may work. Registering it does not show that a restore works, so
try one.

A project has one object store. It can change only while the project has no databases and no
backups. To change the keys of a store, use **Replace keys**: the new ones are tested first, and the
old ones stay in use if they fail.

If a store stops taking backups, the pages of its databases say so, and an alert fires when
monitoring is on. Databases serve meanwhile, and their storage fills with the log that is not
archived.

## The catalog: Postgres versions and extensions

**Administration > Postgres** has the versions and extensions on offer. Only standard images of the
CloudNativePG project are used.

- **A new minor version.** When you publish one, the databases on that major version move to it in
  their maintenance windows. Owners can apply it sooner, or put it off for a limited time.
- **A new major version** is offered, and never applied by itself.
- **Extensions.** Withdrawing one stops others from enabling it. Databases that have it keep it.
- **A version you withdraw** cannot be restored to either. Keep a major version on offer for as long
  as backups from it are kept.

**Sizes** are the compute sizes that people choose from. Changing one restarts the databases of that
size. **Parameters** are the Postgres settings that people may change, with the range of each.
Isotope refuses those that backups, failover or upgrades depend on.

## Projects, groups and quotas

A project has databases, a quota, and Catalyst groups with a role each. A person has the highest
role that their groups give them.

| Role | Can |
|---|---|
| Viewer | See status, metrics, logs and history. |
| Member | Also create databases, run SQL that reads, and do everything with the databases they created. |
| Owner | Also do everything with every database of the project, and change its groups and maintenance window. |
| Platform administrator | Everything, in every project, and all that is in this guide. |

Who is in a group is decided in Catalyst. Somebody who is deactivated there is out of Isotope within
a minute.

The **quota** is the CPU, memory, storage and number of databases that a project can use together.
Every instance counts, and a stopped database counts with its storage only. Backups are reported
under **Usage** and are not limited. **Limits** has the quota that projects have when they have none
of their own, and how long credentials, backups and records last.

A project can be deleted when it has no databases, and no backups of deleted ones.

## Emergencies: superuser access

No access that people and applications get is a superuser's. When nothing else will do, a platform
administrator can become a superuser of one database, on its **Connect** page, for at most 24 hours.
You type the database's name to confirm, and the password is shown once. It needs access from
outside to be on for that database.

The beginning and the end are in the database's history and the audit trail. What you change stays
when the access ends, and a superuser can break what Isotope needs to look after the database.

Agents cannot do this, and neither can access tokens.

## No approvals in version 1

**Nothing in Isotope waits for another person to approve it.** What somebody's role and quota allow
happens at once, whether they ask in the console or through an agent. That includes deleting a
database, opening it to outside addresses, and a major upgrade. Typing a name in the console guards
against a slip, and is no approval. Agents are not asked for it.

This is what stands in for approvals:

- **The audit trail.** Every action is recorded before it is done, with the person, the agent that
  acted for them, and what became of it. Refused attempts are in it too. If it cannot be recorded,
  it is not done. Each project has its trail, and **Administration > Audit trail** has the whole
  one.
- **Deletion protection.** While it is on, a delete is refused, an administrator's too. Whoever
  manages the database can switch it off. It is on from the start for highly available databases,
  and off for single ones.
- **Restore after delete.** The last changes of a database are backed up before it is deleted. It
  can be restored as a new database until its backups expire: 7 days unless somebody chose
  otherwise.

So give the role of owner to few people. To keep an agent from changing anything, use an access
token for reading only. To keep all of them from it, set `mcp.readOnly` in the chart's values.

## Worth knowing

- A database can be deleted only after a last backup. If its object store never answers, the
  deletion waits and says so.
- A failover that nobody planned took 5 to 20 seconds in our tests. After one, the instance that was
  the primary can need up to about five minutes to come back.
- Changes that somebody makes with `kubectl` pass the same checks. They are in the history as an
  administrator's in Kubernetes, without a name.
