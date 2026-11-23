# Power

Turns PCs on with Wake-on-LAN, and shuts them down, restarts, suspends or hibernates them through their agents.

**Setting it up**: install it on the server and on each PC's agent (`sudo unidash module install ./power`). Then add
a server source for each PC (*Server settings → Server sources → Add*, module Power), with:

- *MAC address*: to turn it on. Its network card must have Wake-on-LAN on, in the BIOS and in the system.
- *Agent name*: the PC's agent. Its state follows the agent live: On the moment it connects, Off the moment it
  drops. Shutting down, restarting, suspending and hibernating go through it.
- *Hostname or IP*, for a PC without an agent: its state comes from ping, every 5 seconds.
- *Send to address* and *Other networks*: where the wake-up goes. When the PC is on another network than the
  server, an agent on that network sends it instead (auto), if it has the power module.

Add one more source of kind *panel* for a list of every PC, with their buttons.

**Widgets**

- *Status*: On, Off or Unknown, for how long, and the buttons that apply now: Turn on while it's off, the others
  while it's on. Edit sets which buttons show and whether to say for how long.
- *Power button*: one big button, Turn on while it's off; while it's on, it shuts the PC down, or suspends or
  hibernates it, as set in Edit.
- *Compact*: one line, the state and for how long, without buttons.
- *PCs* (on a panel source): a table of every PC, with its state, for how long and its buttons. Each button acts on
  that PC's own source, so who may press what is set per PC, as for its own widget.
- *PCs, compact* (on a panel source): every PC and its state, as a short list.

After a button, the state says what's happening (*Starting…*, *Shutting down…*, *Restarting…*) until the PC is
really on or off, or gives up after 3 minutes (5 for a restart; 2 to shut down or suspend).

**On the PC**, the agent runs `systemctl poweroff`, `reboot`, `suspend` or `hibernate`: as root when the agent runs
as root (as a service it does), else through `sudo -n`, which needs a sudoers rule for the agent's user.
Hibernating also needs swap at least as big as the memory, and the system set up to resume from it.
