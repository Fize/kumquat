package service

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Claims identify the user only. Role and scope are deliberately absent: they
// are resolved from the database per request so revocation is immediate.
type Claims struct {
	UserID   string `json:"userId"`
	Username string `json:"username"`
	jwt.RegisteredClaims
}

type JWTService struct {
	secret              []byte
	expireDuration      time.Duration
	resetExpireDuration time.Duration
}

func NewJWTService(secret string, expire, resetExpire time.Duration) *JWTService {
	return &JWTService{
		secret:              []byte(secret),
		expireDuration:      expire,
		resetExpireDuration: resetExpire,
	}
}

func (s *JWTService) GenerateToken(userPublicID, username string) (string, error) {
	now := time.Now()
	claims := Claims{
		UserID:   userPublicID,
		Username: username,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(s.expireDuration)),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			Issuer:    "kumquat-api",
			Subject:   username,
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.secret)
}

func (s *JWTService) ParseToken(tokenString string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenString, &Claims{}, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return s.secret, nil
	})

	if err != nil {
		return nil, err
	}

	if claims, ok := token.Claims.(*Claims); ok && token.Valid {
		return claims, nil
	}

	return nil, errors.New("invalid token")
}

func (s *JWTService) GetExpireDuration() time.Duration {
	return s.expireDuration
}

func (s *JWTService) GetResetExpireDuration() time.Duration {
	return s.resetExpireDuration
}
