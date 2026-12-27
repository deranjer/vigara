-- name: ListPublications :many
SELECT * FROM published_services
WHERE NOT sqlc.arg(visible_only)::boolean OR (published AND NOT orphaned)
ORDER BY name, id;

-- name: CreatePublication :one
INSERT INTO published_services
(stack_id, compose_service, name, url, icon, description, categories, widget_type, source, published)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
RETURNING *;

-- name: UpdatePublication :one
UPDATE published_services SET
stack_id=$1, compose_service=$2, name=$3, url=$4, icon=$5, description=$6, categories=$7,
widget_type=$8, published=$9, orphaned=false, updated_at=clock_timestamp(),
source=CASE WHEN source='manual' THEN source ELSE 'homepage:' || $2::text END
WHERE id=$10 AND updated_at=$11 AND (NOT orphaned OR sqlc.arg(rebind)::boolean)
RETURNING *;

-- name: UnpublishService :one
UPDATE published_services SET published=false, updated_at=clock_timestamp()
WHERE id=$1 AND NOT orphaned AND updated_at=$2 RETURNING *;

-- name: OrphanServices :execrows
UPDATE published_services SET published=false, orphaned=true, updated_at=clock_timestamp()
WHERE stack_id=$1 AND NOT orphaned;

-- name: ListServiceCredentials :many
SELECT id, audience, show_vigara_link, expires_at FROM service_credentials
WHERE revoked_at IS NULL ORDER BY created_at;

-- name: IssueServiceCredential :one
INSERT INTO service_credentials(audience, token_hash, show_vigara_link, expires_at)
VALUES ($1,$2,$3,$4) RETURNING id;

-- name: RotateServiceCredential :one
UPDATE service_credentials SET token_hash=$1, expires_at=$2
WHERE id=$3 AND revoked_at IS NULL RETURNING id;

-- name: RevokeServiceCredential :one
UPDATE service_credentials SET revoked_at=now()
WHERE id=$1 AND revoked_at IS NULL RETURNING id;

-- name: VerifyServiceCredential :one
SELECT show_vigara_link FROM service_credentials
WHERE token_hash=$1 AND scope='services.read' AND revoked_at IS NULL AND expires_at>now();
