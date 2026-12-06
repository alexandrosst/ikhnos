---
id: sign-in
title: "3. Sign in"
description: Read the one-time admin password from the server's log, open the interface, and choose a password of your own.
---

<StepBar n={3} of={6} title="Sign in" />

# Sign in

The server has just started on an empty database, so it has one account, `admin`, with a password generated for you. It prints that password once, in its log, the first time it starts.

<Video src="sign-in" label="The server's log shows the one-time password; it is typed in, replaced by one of your own, and the organisation is named" caption="Sign in for the first time: the one-time password, a password of your own, and a name for the organisation. The password on screen is an example." />

## Get the first password

```bash
kubectl -n ikhnos logs deployment/ikhnos-server | grep -A2 'First start'
```

<See>
A line that says `First start: sign in as admin with the one-time password`, followed by the password, and a note that you will be asked to choose a new one straight away.
</See>

Copy the password. It works once, for one purpose: to get you to the screen where you choose your own.

## Open the interface

The interface is not exposed outside the cluster by default, which is the safe default. Reach it with a tunnel from your machine:

```bash
kubectl -n ikhnos port-forward service/ikhnos-server 8080:8080
```

Leave that running, and open **https://localhost:8080** in a browser.

Your browser will warn that the certificate is not trusted. The server created a self-signed certificate for this trial, which your browser cannot verify. Continue through the warning to open the interface.

:::info[For a local trial]
`kubectl port-forward` uses an encrypted connection to the Kubernetes API server. If you prefer to use plain HTTP inside that tunnel, add `--set admin.behindTlsProxy=true` to the Helm command from step 2 and open `http://localhost:8080`. Use this for a tunnel to your own machine, not for public access.
:::

## The sign-in page

<Shot src="journey/signin" alt="The ikhnos sign-in page with a username and password field" caption="The sign-in page. Type admin and the password from the log." />

Type `admin` and the password, and press **Sign in**. At the foot of the page, above the credits, it says which version of the server you are talking to; that is the number to quote in a bug report.

## Choose your own password

<Shot src="journey/new-password" alt="The Choose a new password screen with its rules listed" caption="Because the first password was generated for you, the server will not let you go further until you replace it." />

The rules are listed on the page as you type: 12 to 128 characters, not the same as your username, not one character repeated, and at least one number and one symbol. A few random words with a number and a symbol work well, and are easy to remember.

## Your empty landscape

<Shot src="journey/first-run" alt="The empty Topology page with a Getting started checklist showing four steps, none done" caption="The empty state. The checklist is worked out from what the server holds, never from what anyone clicked, so it is true after a reload, from another browser, and when a colleague did a step." />

<See>
The **Topology** page, empty, with a **Getting started** list of four steps and a prompt to connect a cluster. Along the left, the menu groups: Explore, Infrastructure, Telemetry and Manage. A small dot on your avatar reminds you to add a second sign-in step (the account menu has the shortcut). It is worth doing at some point; it is not needed now.
</See>

You are in. The rest of this journey happens from this page.

[Next: connect a cluster →](./connect-a-cluster.md)
