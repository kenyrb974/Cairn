package mongostore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/store"
)

// users holds console accounts with PBKDF2 password hashes. Accounts are
// disabled, never deleted.
func (s *Store) ensureUserIndexes(ctx context.Context) error {
	_, err := s.db.Collection("users").Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "name", Value: 1}}, Options: options.Index().SetUnique(true).SetName("name_unique")},
		// Partial: most accounts have no external sign-in.
		{Keys: bson.D{{Key: "identities.issuer", Value: 1}, {Key: "identities.subject", Value: 1}},
			Options: options.Index().SetUnique(true).SetName("identity_unique").
				SetPartialFilterExpression(bson.D{{Key: "identities.subject", Value: bson.D{{Key: "$exists", Value: true}}}})},
	})
	if err != nil {
		return fmt.Errorf("mongo index users: %w", err)
	}
	return nil
}

func (s *Store) CreateUser(ctx context.Context, u store.User) error {
	_, err := s.db.Collection("users").InsertOne(ctx, u)
	if mongo.IsDuplicateKeyError(err) {
		return store.ErrUserExists
	}
	return err
}

func (s *Store) UserByName(ctx context.Context, name string) (store.User, error) {
	var u store.User
	err := s.db.Collection("users").FindOne(ctx, bson.D{{Key: "name", Value: name}}).Decode(&u)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return u, store.ErrNotFound
	}
	return u, err
}

func (s *Store) ListUsers(ctx context.Context) ([]store.User, error) {
	cur, err := s.db.Collection("users").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "name", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []store.User
	return out, cur.All(ctx, &out)
}

func (s *Store) SetPassword(ctx context.Context, name, hash string) error {
	res, err := s.db.Collection("users").UpdateOne(ctx, bson.D{{Key: "name", Value: name}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "password_hash", Value: hash}}}})
	if err == nil && res.MatchedCount == 0 {
		return store.ErrNotFound
	}
	return err
}

func (s *Store) DisableUser(ctx context.Context, name string, at time.Time) error {
	res, err := s.db.Collection("users").UpdateOne(ctx,
		bson.D{{Key: "name", Value: name}, {Key: "disabled_at", Value: bson.D{{Key: "$exists", Value: false}}}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "disabled_at", Value: at.UTC()}}}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		_, err := s.UserByName(ctx, name)
		return err
	}
	return nil
}

func (s *Store) SetRoles(ctx context.Context, name string, roles []string) error {
	res, err := s.db.Collection("users").UpdateOne(ctx, bson.D{{Key: "name", Value: name}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "roles", Value: roles}}}})
	if err == nil && res.MatchedCount == 0 {
		return store.ErrNotFound
	}
	return err
}

func (s *Store) SetTOTP(ctx context.Context, name, secret string, since *time.Time, recovery []string) error {
	var upd bson.D
	if secret == "" {
		upd = bson.D{{Key: "$unset", Value: bson.D{{Key: "totp_secret", Value: ""}, {Key: "totp_since", Value: ""}, {Key: "totp_last_step", Value: ""}, {Key: "recovery_codes", Value: ""}}}}
	} else {
		var at any
		if since != nil {
			at = since.UTC()
		}
		upd = bson.D{
			{Key: "$set", Value: bson.D{{Key: "totp_secret", Value: secret}, {Key: "totp_since", Value: at}, {Key: "recovery_codes", Value: recovery}}},
			{Key: "$unset", Value: bson.D{{Key: "totp_last_step", Value: ""}}},
		}
	}
	res, err := s.db.Collection("users").UpdateOne(ctx, bson.D{{Key: "name", Value: name}}, upd)
	if err == nil && res.MatchedCount == 0 {
		return store.ErrNotFound
	}
	return err
}

func (s *Store) SealTOTP(ctx context.Context, name, old, sealed string) error {
	_, err := s.db.Collection("users").UpdateOne(ctx, bson.D{{Key: "name", Value: name}, {Key: "totp_secret", Value: old}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "totp_secret", Value: sealed}}}})
	return err
}

// UseTOTPStep only moves the step forward, in one atomic update, so two
// logins racing with the same code cannot both pass.
func (s *Store) UseTOTPStep(ctx context.Context, name string, step int64) (bool, error) {
	filter := bson.D{{Key: "name", Value: name}, {Key: "$or", Value: bson.A{
		bson.D{{Key: "totp_last_step", Value: bson.D{{Key: "$exists", Value: false}}}},
		bson.D{{Key: "totp_last_step", Value: bson.D{{Key: "$lt", Value: step}}}},
	}}}
	res, err := s.db.Collection("users").UpdateOne(ctx, filter, bson.D{{Key: "$set", Value: bson.D{{Key: "totp_last_step", Value: step}}}})
	if err != nil {
		return false, err
	}
	return res.MatchedCount == 1, nil
}

func (s *Store) UseRecoveryCode(ctx context.Context, name, hash string) (bool, error) {
	res, err := s.db.Collection("users").UpdateOne(ctx,
		bson.D{{Key: "name", Value: name}, {Key: "recovery_codes", Value: hash}},
		bson.D{{Key: "$pull", Value: bson.D{{Key: "recovery_codes", Value: hash}}}})
	if err != nil {
		return false, err
	}
	return res.MatchedCount == 1, nil
}

func (s *Store) UserByIdentity(ctx context.Context, issuer, subject string) (store.User, error) {
	var u store.User
	err := s.db.Collection("users").FindOne(ctx, bson.D{{Key: "identities", Value: bson.D{{Key: "$elemMatch",
		Value: bson.D{{Key: "issuer", Value: issuer}, {Key: "subject", Value: subject}}}}}}).Decode(&u)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return u, store.ErrNotFound
	}
	return u, err
}

// AddIdentity: the filter keeps one identity per provider on the account,
// the unique index keeps an identity on one account.
func (s *Store) AddIdentity(ctx context.Context, name string, i store.Identity) error {
	res, err := s.db.Collection("users").UpdateOne(ctx,
		bson.D{{Key: "name", Value: name}, {Key: "identities.issuer", Value: bson.D{{Key: "$ne", Value: i.Issuer}}}},
		bson.D{{Key: "$push", Value: bson.D{{Key: "identities", Value: i}}}})
	if mongo.IsDuplicateKeyError(err) {
		return store.ErrIdentityTaken
	}
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		if _, err := s.UserByName(ctx, name); err != nil {
			return err
		}
		return store.ErrIdentityTaken
	}
	return nil
}

func (s *Store) RemoveIdentity(ctx context.Context, name, issuer string) error {
	res, err := s.db.Collection("users").UpdateOne(ctx, bson.D{{Key: "name", Value: name}},
		bson.D{{Key: "$pull", Value: bson.D{{Key: "identities", Value: bson.D{{Key: "issuer", Value: issuer}}}}}})
	if err == nil && res.MatchedCount == 0 {
		return store.ErrNotFound
	}
	return err
}
