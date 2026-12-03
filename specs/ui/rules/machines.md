# Machines

The rules behind [the Machines overview](../machines.md). Area code: `ui-machines`.

## What is read

**R-ui-machines-10** The pages read the trees the controller recorded and the definition recorded at each location, as the controller, and no directory. A location's definition is read again only when a submit changed it. *Test:* `Test_ui_machines_definition_is_read_once_per_submit`

**C-ui-machines-06** The Machines page has no address that writes to the store or runs a command, and shows no form. `corbie run submit` changes a tree, and a second way to change one would be a second path. *Test:* `Test_ui_machines_pages_only_read`

## The list

**R-ui-machines-01** The list holds each tree by its prefix, with its client and the directory last submitted there, and under it the machine at each of its locations: its type's icon, its location written from the prefix, its type and name, its lifetime, its location whole in its location's tooltip, and its `description:` in the tooltip of its type and name. *Test:* `Test_ui_machines_list_shows_what_each_item_is`

## A machine

**R-ui-machines-13** A machine shows its `description:`, its location, a link to the Runs page narrowed to it, its lifetime and what starts its runs, `limits: { runs: }`, its `update:` and what a changed file does to its runs, who its `receive:` lets send to it and call it, the `send:` entries of its `allow:`, or `all`, and for an agent the location each tool or toolkit written `call:` calls, with the tools and toolkits that call it, given once where `allow:` also names it, and the permissions its `approve:` lists. *Test:* `Test_ui_machines_a_machine_shows_its_location`

**R-ui-machines-05** Choosing a machine shows its drawing, unfolded as the address says. *Test:* `Test_ui_machines_drawing_unfolds_as_the_address_says`

**R-ui-machines-14** Machines gives Runs the address of the machine recorded at a location, `/machines?at=<location>` with `open=<card path>` for each card unfolded down to a child, and none where no machine is recorded there. *Test:* `Test_ui_machines_a_runs_machine_is_found_by_its_location`

**R-ui-machines-16** A machine's location gives how many root runs there are running and how many failed today, and each state and running stage of its drawing gives how many of the UI's client's running runs at the location are in it, from each run's latest step; another client's runs are counted at the location only. The counts follow the store. *Test:* `Test_ui_machines_a_location_counts_its_runs`, `Test_ui_machines_location_row_says_its_counts`, `Test_ui_machines_drawing_counts_the_runs_in_each_state`, `Test_ui_machines_counts_follow_the_store`

**R-ui-machines-17** A card's name on a drawing links to the Definition tab, which shows the lines written at the card's file and line lit, in place; a card of a machine unfolded inside another has no such link. *Test:* `Test_ui_machines_card_opens_its_line`

**R-ui-machines-18** Machines gives Runs the values of the definition now recorded at a run's location that differ from the definition the run started with, and each script and child machine whose contents differ; none where they are the same, and none where no machine is recorded there. *Test:* `Test_ui_machines_a_run_differs_from_the_definition_recorded`

**R-ui-machines-12** Definition shows the definition recorded at the location: its type and name, then its fields by name, each value with the file and line it was submitted from. *Test:* `Test_ui_machines_definition_shows_where_each_value_is_from`

## Secrets and values

**R-ui-machines-04** The page lists each secret and each value a machine uses, read from its definition, its child machines included, and where each is set: the location nearest the machine's, at it or above, or `not set` at its location or above. *Test:* `Test_ui_machines_secrets_and_values_used_are_listed`

## Interfaces

Machines uses Pages for the shell, the stream and its errors (`page.Shell`, `page.Write`, `page.Stream`, `page.Error`), and its tests use `pagetest.Run`, and Drawing to draw a definition (`drawing.Unfolded`, `drawing.Unfold`), and to write an address as a drawing does (`drawing.Address`). Serve gives it the controller and its store (`Config.Controller`, `Config.Store`), the list of runs the UI reads (`Config.List`), the client it acts as (`Config.Client`), and a run's state after its latest step as the Runs page reads it (`Config.Latest`), and Runs asks it for the address of the machine at a location (`Pages.Href`), and how the definition a run started with, by its reference, differs from the one recorded at its location (`Pages.Differs`). It reads a tree and the file recorded at a location by the controller's own reader (`controller.ReadTree`, `controller.ReadRecorded`).
