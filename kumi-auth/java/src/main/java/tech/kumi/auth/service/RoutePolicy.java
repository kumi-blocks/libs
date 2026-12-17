package tech.kumi.auth.service;

import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import tech.kumi.auth.entity.AuthClaims;
import tech.kumi.contracts.kumi.errors.ErrorCode;
import tech.kumi.core.error.KumiException;

public class RoutePolicy {

    private final Map<String, String> permissions;
    private final Set<String> authenticatedOnly;

    public RoutePolicy(Map<String, String> permissions, Set<String> authenticatedOnly) {
        Map<String, String> checked = new TreeMap<>();
        permissions.forEach((pattern, permission) -> {
            try {
                checked.put(pattern, PermissionParser.parsePermission(permission));
            } catch (IllegalArgumentException e) {
                throw new IllegalArgumentException("route \"" + pattern + "\": " + e.getMessage(), e);
            }
        });
        for (String pattern : authenticatedOnly) {
            if (checked.containsKey(pattern)) {
                throw new IllegalArgumentException(
                        "auth: route \"" + pattern + "\" has a permission and is also authenticated-only");
            }
        }
        this.permissions = Map.copyOf(checked);
        this.authenticatedOnly = Set.copyOf(new HashSet<>(authenticatedOnly));
    }

    public static RoutePolicy createDenyAll() {
        return new RoutePolicy(Map.of(), Set.of());
    }

    public void authorize(AuthClaims claims, String pattern) {
        if (authenticatedOnly.contains(pattern)) {
            if (claims == null) {
                throw new KumiException(ErrorCode.UNAUTHENTICATED, "no verified token");
            }
            return;
        }
        String permission = permissions.get(pattern);
        if (permission == null) {
            throw new KumiException(
                    ErrorCode.INSUFFICIENT_SCOPE, "route \"" + pattern + "\" has no permission defined");
        }
        requirePermission(claims, permission);
    }

    public static void requirePermission(AuthClaims claims, String permission) {
        if (claims == null) {
            throw new KumiException(ErrorCode.UNAUTHENTICATED, "no verified token");
        }
        if (!claims.allows(permission)) {
            throw new KumiException(ErrorCode.INSUFFICIENT_SCOPE, "missing scope " + permission);
        }
    }

    public List<String> listPatterns() {
        Set<String> patterns = new TreeSet<>(permissions.keySet());
        patterns.addAll(authenticatedOnly);
        return List.copyOf(patterns);
    }

    public List<String> listPermissions() {
        return List.copyOf(new TreeSet<>(permissions.values()));
    }
}
