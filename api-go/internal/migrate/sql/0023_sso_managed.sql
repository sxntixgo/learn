-- Accounts created by an SSO sign-in. The identity provider's groups decide who
-- may sign in over SSO (learn-admins / learn-teachers / learn-users, gokit
-- rolemap) and, for these accounts only, their role at every SSO sign-in.
-- Invited (password) accounts keep the roles set in the app.
alter table users add column if not exists sso_managed boolean not null default false;
