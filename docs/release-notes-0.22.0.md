# 0.22.0

A node that has left the mesh can now be taken away from every machine without editing any of them: the signed node list retires it. Nothing changes on a machine until a list retires a node.

**The signed node list retires nodes.** `aivoicebus release nodes` reads the `# removed TIME name:alias:ip` lines in `deploy/nodes.conf` and signs them in as `retired`. A machine on this release that learns the list stops using a retired node, even one its `AIVOICEBUS_URL` names, and `status`, `mesh` and `aivoicebus nodes` say it is retired. The list applies only to a machine whose `AIVOICEBUS_URL` names a node the list keeps, so it never takes away every node a machine has: a machine configured for retired nodes alone keeps using them, and `status` says to run `aivoicebus join --url`. Older releases ignore the field and keep trying the node. (#101)

**`deploy/remove-node.sh`, the mirror of `add-node.sh`.** A dry run by default. It refuses to leave fewer than two nodes, waits until the remaining nodes hold everything the leaving one holds (records and shared files), takes it out of `nodes.conf` and the peer lists, and leaves the `# removed` line the signed list reads. `--stop` then stops the node, once nothing names it and it holds no only copy. (#98)

**No timer writes into a node's data directory.** The record of which kind of token each machine used is written by requests and when the node stops, not by a background timer. Tests that failed on loaded CI workers now wait for what they depend on. (#177)

**Updating.** `aivoicebus update`. Retiring a node needs no node upgrade: nodes only store and serve the list.
