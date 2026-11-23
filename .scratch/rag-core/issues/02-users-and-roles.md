# 02: Users and roles

**What to build:** An Admin manages who can use the instance: creates or invites Users with a role (Admin or Member), changes roles, deactivates Users. Members can use the product but are refused every admin screen and admin endpoint.

**Blocked by:** 01

**Status:** ready-for-agent

- [ ] Admin can create a User with email, password or invite, and role
- [ ] Admin can change a User's role and deactivate a User; a deactivated User's sessions stop working
- [ ] The last active Admin cannot be demoted or deactivated
- [ ] A Member gets 403 on every admin endpoint, and the admin navigation is hidden in the UI
- [ ] There is no self-registration endpoint
