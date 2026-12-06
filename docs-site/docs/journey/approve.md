---
id: approve
title: "5. Approve it"
description: Read the approval code from the agent's own pod log, type it into ikhnos, and watch the cluster become part of your landscape.
---

<StepBar n={5} of={6} title="Approve it" />

# Approve it

The agent is running, but it does not become trusted until you approve it. Read a code from its pod log and enter the code in the interface. Someone needs access to the cluster to read that log.

<Video src="approve" label="The approval code is read from the agent's log, typed into the Agents page, and the cluster appears with its services" caption="Reading the code, approving it, and the cluster arriving in the lists and in Topology." />

## Why approval is needed

The install token allows an agent to try to connect. The code lets you check that the agent which arrived is the one you meant to add.

When the agent first contacts the server, it creates a short code and prints it only in its own pod log. The code is not sent to the server. Entering it in the interface confirms that someone with cluster access has checked this agent.

## Read the code

Run this against the cluster where you installed the agent:

```bash
kubectl -n ikhnos-system logs deploy/ikhnos-agent | grep -i 'approval code' | grep -oE '[A-Z0-9]{4}-[A-Z0-9]{4}'
```

<See>
One line with a code shaped like `K7QM-4TXD`, and nothing else.
</See>

## Enter the code

If the Connect a cluster dialog is still open, it moves to **You approve it**. Otherwise, open **Agents** and choose **Review approval** on the pending agent.

The approval card shows the agent's version, connection address, and access level. Check that the details look right, enter the code, and choose **Approve**. You can lower the access level on the card before approving. Choose **Reject** if you do not recognize the agent.

If an older agent has no approval code, the interface shows a cluster fingerprint and a command to check it. Compare the values before approving.

Type the code into the **Approval code** field. Case, dashes and spaces do not matter. Press **Approve**. If this is not an agent you recognise, **Reject** is next to it.

:::caution[Five wrong codes end the request]
Five wrong attempts reject the request permanently, and the card shows how many are left. If that happens, connect the cluster again with a fresh token. Every enrollment needs a code; there is no setting that skips it.
:::

## What happens next

The server approves the agent, and the wizard moves to **Discovering** and then **Connected**. The agent starts sending the cluster information it is allowed to report.

<See>
On the **Agents** page, the agent shows **Approved** and **Connected** with a recent check-in. The checklist on Topology disappears, and the cluster's nodes, namespaces, and services begin to appear.
</See>

<details>
<summary>Certificate and older-agent details</summary>

After approval, the server issues the agent a certificate. The agent and server use these certificates to identify each other over mutual TLS. The certificate lasts 24 hours and renews automatically at the halfway point. An offline agent can rejoin without a new token for up to 60 days after its certificate expires.

An older agent without an approval code shows a cluster fingerprint instead: the ID of its `kube-system` namespace. The interface provides a command to read the fingerprint from the cluster. Compare the values before approving.

</details>

## If it did not work

| You see | Usually means | What to do |
|---|---|---|
| The log has no code | The agent has not reached the server yet, or an older pod was replaced. | Check the agent's log for the reason, and the previous step's table. |
| The code is rejected | A typo, or the code is from an earlier pod. | Read it again from the current pod. The card counts your attempts. |
| The request expired | The server waits up to 24 hours for approval, then the agent asks again by itself with a new code. | Read the new code and approve it. |

[Next: explore →](./explore.md)
