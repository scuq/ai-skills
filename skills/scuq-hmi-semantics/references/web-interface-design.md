# Web interface design

## BLUF

Build each view around the operator's main decision.
Give important evidence a stable location.
Use the HMI rules for the meaning of every state, alert, and control.

## Plan the view

1. Write one sentence that gives the operator's task and the evidence needed for it.
2. Inspect adjacent views, shared components, and tokens. Reuse their typography, spacing, and controls. For a new application, define a small type and spacing scale with neutral surfaces.
3. Sketch the first viewport. Place the page title, scope, and current state where the operator starts reading. Place controls next to their targets. Give secondary detail a drawer or a detail page.
4. Choose the layout by the task. Use a table for comparison across records. For metrics that answer distinct questions, use a small set of summary cards. For an action with several steps, use a page.
5. Use headings, alignment, spacing, and weight to show the order of importance. Align numbers for comparison. Reserve semantic colors for their defined meanings. Remove repeated headings, labels, and status badges. If a standalone informational view has no alerts, use its status summary without adding an alert panel.

## Example layouts

| View | Reading order and placement | Narrow layout |
| --- | --- | --- |
| Read-only service overview | Put service status, scope, and freshness near the title. Show the affected services first in a list with state labels and icons. Give each count its coverage. | Stack the summary above the list. Keep the state, affected service, and age together. |
| Operations queue | Keep the alert area in its usual position. Put filters and matched and total counts above the table. Show the count of action-required records outside the view. Align comparable values. Put secondary fields in record details. | Put required fields first. If comparison still needs a table, scroll the table region and keep the alert area outside it. |
| Bulk change detail | Keep selection scope and environment counts beside the action area. Show current and proposed values in the preview. Report actual state and failures per record after apply. | Keep the action summary beside the controls. Stack the record details in the same reading order. Keep the alert area and focused control visible. |

## Check the rendered view

- At desktop and narrow widths, locate the highest priority state, the affected records, and the next action.
- Use the keyboard to select a record, open its details, and return to it. On a narrow screen with an active alert, scroll and tab through the view. Keep the alert target, required response, and focused control visible. If the alert area crowds the view, move secondary alert metadata to the linked record.
- Render normal, unknown, stale, loading, and error data where applicable. For actions, render pending and partial failure. Check that the labels, icons, and layout preserve the meaning without color.
