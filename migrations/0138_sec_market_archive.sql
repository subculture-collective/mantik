-- SEC insider-filing case archive (#314). A finished case (its research is
-- written and the case is closed) leaves the routing state for this table,
-- under the kind sec_case, with the receipt, routing input, trigger and case it
-- made. The kind is one hash chain numbered from 1; the routing state pins its
-- head. Rows never change, and the table's trigger still refuses updates and
-- deletes.
ALTER TABLE mantik_social_archive DROP CONSTRAINT IF EXISTS mantik_social_archive_kind_check;
ALTER TABLE mantik_social_archive ADD CONSTRAINT mantik_social_archive_kind_check CHECK (kind IN ('entry','dispatch','sec_case'));
-- Older binaries refuse schema 138 when they start; this comment records why.
COMMENT ON TABLE mantik_social_archive IS 'schema138: social entries and dispatches, and finished SEC insider-filing cases (kind sec_case)';
