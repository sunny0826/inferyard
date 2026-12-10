"""Shared community authentication and benchmark submission client."""

from inferyard.community.auth import (
    DEFAULT_COMMUNITY_WEBSITE_URL,
    DEFAULT_SUPABASE_PUBLISHABLE_KEY,
    DEFAULT_SUPABASE_URL,
    auth_credentials_path,
    auth_status,
    community_website_url,
    login_with_github,
    logout,
    refresh_access_token,
    supabase_publishable_key,
    supabase_url,
)
from inferyard.community.submission import (
    COMMUNITY_SUBMISSION_SCHEMA_VERSION,
    project_run_to_submission,
    submit_benchmark,
)

__all__ = [
    "COMMUNITY_SUBMISSION_SCHEMA_VERSION",
    "DEFAULT_COMMUNITY_WEBSITE_URL",
    "DEFAULT_SUPABASE_PUBLISHABLE_KEY",
    "DEFAULT_SUPABASE_URL",
    "auth_credentials_path",
    "auth_status",
    "community_website_url",
    "login_with_github",
    "logout",
    "project_run_to_submission",
    "refresh_access_token",
    "submit_benchmark",
    "supabase_publishable_key",
    "supabase_url",
]
