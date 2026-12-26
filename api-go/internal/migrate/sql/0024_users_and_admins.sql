-- Two roles instead of three, and no invitations.
--
--   user   reads what is shared with them, and makes and shares courses
--   admin  can do all a user can, and manages the server too
--
-- An account is active, waiting (it registered, and an admin has yet to accept
-- it) or off. Nobody is invited to the instance any more: single sign-on or
-- registration brings people in. A course is seen by its owner and by the
-- people the owner shared it with (an active row in `enrollments`), so its
-- `visibility` is gone as well.

alter table users add column role   text not null default 'user'   check (role in ('user', 'admin'));
alter table users add column status text not null default 'active' check (status in ('active', 'waiting', 'off'));

update users u set role = 'admin'
 where exists (select 1 from user_roles r where r.user_id = u.id and r.role = 'admin');

-- An operator account and its learner account were one person (`operator_for`).
-- They become one: the learner account keeps its progress, courses and badges
-- and becomes the admin; the operator account goes, and what it made goes with
-- the person. The audit log keeps the old id: it is append-only.
do $$
declare
  pair record;
begin
  for pair in select id as operator, operator_for as person from users
               where operator_for is not null and role = 'admin'
  loop
    update users set role = 'admin' where id = pair.person;
    update courses       set owner_id   = pair.person where owner_id   = pair.operator;
    update badges        set created_by = pair.person where created_by = pair.operator;
    update annotations   set author_id  = pair.person where author_id  = pair.operator;
    update rubric_scores set scored_by  = pair.person where scored_by  = pair.operator;
    delete from sessions where user_id = pair.operator::text;
    -- activity_events lets its rows go only with the person they belong to (0017).
    perform set_config('app.erasing_user', pair.operator::text, true);
    delete from users where id = pair.operator;
  end loop;
  perform set_config('app.erasing_user', '', true);
end $$;

-- Courses nobody owned were the instance's own, run by its admins: the first
-- admin owns them now, and can hand them on.
update courses
   set owner_id = (select id from users where role = 'admin' order by created_at, id limit 1)
 where owner_id is null;

-- The one definition of who sees a course: its owner, and whom it is shared with.
create view readable_courses as
  select owner_id as user_id, id as course_id from courses where owner_id is not null
  union
  select user_id, course_id from enrollments where status = 'active';

-- "invited" was never a state anybody could be in.
update enrollments set status = 'withdrawn' where status = 'invited';
alter table enrollments drop constraint enrollments_status_known;
alter table enrollments add constraint enrollments_status_known check (status in ('active', 'withdrawn'));

drop table user_roles;
drop table invites;
alter table users drop column operator_for;
alter table users drop column platform_invite_budget;
alter table courses drop column visibility; -- and its index and check

-- Whose import it was: people see their own runs, admins also those of the command line.
alter table import_runs add column started_by uuid references users (id) on delete set null;

-- Whether people may register while single sign-on is off.
create table registration (
  id    smallint primary key default 1 check (id = 1),
  open  boolean not null default true
);
insert into registration (id) values (1);
