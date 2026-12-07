# Operand manifests

This directory will hold the Training API operand manifests (REST service
deployment, service, route, RBAC) that the operator renders and applies into
`spec.appNamespace`, following the odh-trainer-operator pattern
(`/opt/manifests-template` baked into the operator image).

Source of truth for the operand is the training-service Helm chart:
https://github.com/opendatahub-io/training-service

To be populated as part of the operand deployment work (RHAI-19131 follow-up).
