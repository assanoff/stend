# Written by stend init: the application answers HTTP inside the
# stand, with any status. {{host}} is vars.host of .stend/stend.yaml.
GET http://{{host}}/
[Options]
retry: 30
retry-interval: 1s
HTTP *
