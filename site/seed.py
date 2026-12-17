"""Print the Northwind scenario with a short history for Pages captures."""
import json
from pathlib import Path
import sys

source = Path(__file__).resolve().parents[1] / 'demo' / 'company.json'
scenario = json.loads(source.read_text())
history = scenario['generate']
history['days'] = 14
history['projects'] = [project for project in history['projects'] if project['project'] in {'pay', 'plat', 'web'}]
history['service'].update(requestsPerWeek=3, incidentShare=0.5)
history.pop('services', None)
for index, (issue_type, summary, status) in enumerate([
    ('Bug', 'Restore the delivery estimate after changing country', 'To Do'),
    ('Task', 'Verify keyboard navigation in the mobile checkout', 'To Do'),
    ('Story', 'Keep the shopping cart when a customer signs in', 'In Progress'),
    ('Bug', 'Stop duplicate confirmation emails after payment retry', 'In Progress'),
    ('Task', 'Add delivery tracking to the order detail page', 'Done'),
], start=1):
    scenario['workItems'].append({
        'id': f'pages-web-{index}', 'project': 'web', 'type': issue_type,
        'summary': summary, 'reporter': 'nina', 'assignee': 'nina',
        'createdDay': -8 + index,
        'events': [{'day': -2, 'kind': 'transition', 'status': status, 'actor': 'nina'}]
        if status != 'To Do' else [],
    })
sprint_dashboard = next(dashboard for dashboard in scenario['dashboards'] if dashboard['name'] == 'This sprint')
sprint_dashboard['gadgets'].sort(key=lambda gadget: gadget['type'] != 'workload-pie')
json.dump(scenario, sys.stdout)
