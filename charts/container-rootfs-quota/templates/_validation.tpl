{{- define "container-rootfs-quota.validateValues" -}}
{{- if not .Values.driver.backingFsBlockDev -}}
{{- fail "\ndriver.backingFsBlockDev is required and has no default.\nIt must point at the mounted block device used for project-quota operations, for example /dev/dm-0.\nSet it via --set driver.backingFsBlockDev=/dev/dm-0 or in your values file." -}}
{{- end -}}
{{- end -}}
