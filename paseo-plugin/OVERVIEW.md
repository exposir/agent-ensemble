Agent Ensemble for Paseo connects the Paseo desktop, web, and mobile apps to the local Agent Ensemble daemon on your host machine.

It bridges localhost HTTP and Server-Sent Events from the Agent Ensemble daemon through the Paseo daemon, so you can monitor active teams and leaderless swarms, read live streaming progress, launch new sessions, send gateway follow-ups or blackboard tasks, inspect diffs, and resolve human approval gates remotely from your phone without exposing local ports.

Setup requires a running Agent Ensemble daemon on the Paseo host (default address `http://127.0.0.1:7337`, configurable in plugin settings) and Paseo 0.22.4 or later.

Capabilities include a sidebar status row, per-workspace active badges, a responsive full-screen console for desktop and mobile, a workspace panel, the `/ensemble` slash command, optional push notifications when a root team or swarm settles or requests approval, and one-tap daemon startup via local service control. The plugin communicates only with the configured localhost Agent Ensemble daemon and never sends data to external servers.
