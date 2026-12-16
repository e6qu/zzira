"""Print the Northwind scenario with a short history for Pages captures."""
import json
from pathlib import Path
import sys

source = Path(__file__).resolve().parents[1] / 'demo' / 'company.json'
scenario = json.loads(source.read_text())
history = scenario['generate']
history['days'] = 14
history['projects'] = history['projects'][:2]
history['service'].update(requestsPerWeek=3, incidentShare=0.5)
history.pop('services', None)
sprint_dashboard = next(dashboard for dashboard in scenario['dashboards'] if dashboard['name'] == 'This sprint')
sprint_dashboard['gadgets'].sort(key=lambda gadget: gadget['type'] != 'workload-pie')
json.dump(scenario, sys.stdout)
