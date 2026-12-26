-- One trail for Settings, Activity.
--
-- learn writes two: gokit's `audit_events` (sign-ins, sessions, every API
-- change, account changes) and its own older `audit_log` (course sharing and
-- ownership, the first admin, and copies of a few events gokit records too).
-- The Activity screen reads `audit_events`, so every `audit_log` row that
-- gokit doesn't already record is copied there as it is written, and the
-- last 180 days (the trail's retention) are copied once now.
--
-- Skipped, because gokit records them itself: auth.login (signin.ok),
-- auth.logout_all (signout.all) and the account rules' events (account.*,
-- registration.changed). `meta` becomes the event's detail with every value
-- as text, the shape audit_events' detail column holds.

create or replace function audit_log_detail(meta jsonb) returns text
language sql immutable as $$
  select nullif((select jsonb_object_agg(key, coalesce(value #>> '{}', ''))
                   from jsonb_each(case when jsonb_typeof(meta) = 'object' then meta else '{}'::jsonb end))::text, '{}')
$$;

create or replace function audit_log_mirrored(action text) returns boolean
language sql immutable as $$
  select action not in ('auth.login', 'auth.logout_all', 'registration.changed') and action not like 'account.%'
$$;

create or replace function audit_log_to_events() returns trigger
language plpgsql as $$
begin
  if audit_log_mirrored(new.action) then
    insert into audit_events (time, type, user_id, action, target, detail)
    values (new.occurred_at, 'activity', coalesce(new.actor_id::text, ''), new.action,
            coalesce(new.target, ''), audit_log_detail(new.meta));
  end if;
  return new;
end
$$;

drop trigger if exists audit_log_to_events on audit_log;
create trigger audit_log_to_events after insert on audit_log
  for each row execute function audit_log_to_events();

insert into audit_events (time, type, user_id, action, target, detail)
select occurred_at, 'activity', coalesce(actor_id::text, ''), action, coalesce(target, ''), audit_log_detail(meta)
  from audit_log
 where audit_log_mirrored(action) and occurred_at > now() - interval '180 days';
